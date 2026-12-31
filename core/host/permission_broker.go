package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type Invocation struct {
	RequestID string          `json:"requestId"`
	Ability   string          `json:"ability"`
	Operation string          `json:"operation"`
	Args      json.RawMessage `json:"args"`
}
type Outcome struct {
	RequestID      string   `json:"requestId"`
	Revision       uint64   `json:"revision"`
	State          string   `json:"state"`
	Missing        []string `json:"missing"`
	Branch         []string `json:"branch"`
	Reason         string   `json:"reason,omitempty"`
	ContinuationID string   `json:"continuationId,omitempty"`
	ExpiresAt      int64    `json:"expiresAt,omitempty"`
}
type Broker interface {
	List(context.Context, uint64, string) AbilityList
	ProbeMany(context.Context, []string) (ProbeList, error)
	Resolve(context.Context, Resolution, bool) (Outcome, error)
	SetPolicy(context.Context, PolicyUpdate, bool) (Ability, error)
	Prepare(context.Context, Invocation) (Outcome, error)
	Resume(context.Context, string) (Outcome, error)
	Cancel(context.Context, string) error
}
type PolicyUpdate struct {
	ID               string `json:"id"`
	AgentPolicy      string `json:"agentPolicy"`
	IfPolicyRevision uint64 `json:"ifPolicyRevision"`
}

var ErrNoTurn = errors.New("no permission request turn")

type Resolution struct {
	RequestID string `json:"requestId"`
	Key       string `json:"key"`
	Action    string `json:"action"`
}
type policy struct {
	Value    string
	Revision uint64
}
type scopeKey struct {
	Profile, Session, Ability, Operation string
	Scope                                [32]byte
	PolicyRevision                       uint64
}
type pending struct {
	scope     scopeKey
	outcome   Outcome
	asked     map[string]bool
	confirmed bool
	decision  chan struct{}
	abort     context.CancelFunc
	until     time.Time
}
type PermissionBroker struct {
	mu, probing                      sync.Mutex
	adapter                          PermissionAdapter
	platform, profile, session, path string
	supports                         func(string) bool
	changed                          func(string, string)
	grants                           map[string]GrantState
	rev                              uint64
	policies                         map[string]policy
	policyUnavailable                bool
	requests                         map[string]*pending
	denied                           map[scopeKey]bool
	now                              func() time.Time
}

var _ Broker = (*PermissionBroker)(nil)

func NewPermissionBroker(platform string, adapter PermissionAdapter, supports func(string) bool, changed func(string, string)) *PermissionBroker {
	session, _ := NewToken()
	return &PermissionBroker{platform: platform, adapter: adapter, supports: supports, changed: changed, now: time.Now, session: session, rev: 1, grants: map[string]GrantState{}, policies: map[string]policy{}, requests: map[string]*pending{}, denied: map[scopeKey]bool{}}
}

// Only the host can change identity. Never deserialize a principal from args.
func (b *PermissionBroker) BeginSession(profile, dir string) (err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer func() {
		b.policyUnavailable = err != nil
		if err != nil {
			// A damaged or inaccessible policy file must never undo a pause.
			for _, d := range catalog.Items {
				b.policies[d.ID] = policy{Value: "off"}
			}
		}
	}()
	b.session, err = NewToken()
	if err != nil {
		return err
	}
	b.profile = profile
	b.rev++
	for _, p := range b.requests {
		b.finishLocked(p, "cancelled", "revoked")
	}
	clear(b.requests)
	clear(b.denied)
	clear(b.policies)
	b.path = ""
	if dir == "" {
		return nil
	}
	b.path = filepath.Join(dir, fmt.Sprintf("agent-policy-%x.json", sha256.Sum256([]byte(profile))))
	raw, err := os.ReadFile(b.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var policies map[string]policy
	if err = json.Unmarshal(raw, &policies); err != nil {
		return err
	}
	if policies == nil {
		return errors.New("missing policy object")
	}
	for id, p := range policies {
		if !validPolicy(p.Value) {
			return errors.New("invalid persisted policy")
		}
		b.policies[id] = p
	}
	return nil
}
func validPolicy(p string) bool              { return p == "on" || p == "ask" || p == "off" }
func (b *PermissionBroker) Revision() uint64 { b.mu.Lock(); defer b.mu.Unlock(); return b.rev }
func (b *PermissionBroker) Invalidate(reason string) {
	b.mu.Lock()
	b.rev++
	b.mu.Unlock()
	if b.changed != nil {
		b.changed("", reason)
	}
}
func (b *PermissionBroker) revokeLocked(key string) {
	for _, p := range b.requests {
		for _, d := range catalog.Items {
			if d.ID != p.scope.Ability {
				continue
			}
			for _, branch := range d.Alternatives {
				if slices.Contains(branch, key) {
					b.finishLocked(p, "cancelled", "revoked")
				}
			}
		}
	}
}
func (b *PermissionBroker) finishLocked(p *pending, state, reason string) Outcome {
	if terminal(state) && p.abort != nil {
		p.abort()
		p.abort = nil
	}
	if terminal(state) && p.decision != nil {
		close(p.decision)
		p.decision = nil
	}
	p.outcome.State = state
	p.outcome.Reason = reason
	p.outcome.Revision = b.rev
	return p.outcome
}
func (b *PermissionBroker) SetPolicy(ctx context.Context, u PolicyUpdate, trustedSettings bool) (Ability, error) {
	if !trustedSettings || u.ID == "" || !validPolicy(u.AgentPolicy) {
		return Ability{}, errors.New("local settings required")
	}
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	items := b.List(ctx, 0, u.ID).Items
	if len(items) != 1 || !items[0].Supported {
		return Ability{}, errors.New("unsupported ability")
	}
	a := items[0]
	b.mu.Lock()
	prev := b.policies[u.ID]
	if b.policyUnavailable || session != b.session || prev.Revision != u.IfPolicyRevision || a.PolicyRevision != prev.Revision {
		b.mu.Unlock()
		return Ability{}, errors.New("stale policy")
	}
	next := policy{u.AgentPolicy, prev.Revision + 1}
	b.policies[u.ID] = next
	if b.path != "" {
		raw, _ := json.Marshal(b.policies)
		err := os.MkdirAll(filepath.Dir(b.path), 0700)
		if err == nil {
			err = os.WriteFile(b.path+".tmp", raw, 0600)
		}
		if err == nil {
			err = os.Rename(b.path+".tmp", b.path)
		}
		if err != nil {
			if prev.Value == "" {
				delete(b.policies, u.ID)
			} else {
				b.policies[u.ID] = prev
			}
			b.mu.Unlock()
			return Ability{}, errors.New("policy save failed")
		}
	}
	b.rev++
	for _, p := range b.requests {
		if p.scope.Ability == u.ID {
			b.finishLocked(p, "cancelled", "revoked")
		}
	}
	log.Printf("agent-policy profile=%x source=local_settings id=%s old=%s new=%s revision=%d at=%d", sha256.Sum256([]byte(b.profile)), u.ID, a.AgentPolicy, next.Value, next.Revision, b.now().UnixMilli())
	b.mu.Unlock()
	if b.changed != nil {
		b.changed(u.ID, "policy")
	}
	return b.List(ctx, 0, u.ID).Items[0], nil
}
func (b *PermissionBroker) Prepare(ctx context.Context, in Invocation) (Outcome, error) {
	if in.RequestID == "" || len(in.RequestID) > 128 || in.Ability == "" || in.Operation == "" {
		return Outcome{}, errors.New("invalid invocation")
	}
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	items := b.List(ctx, 0, in.Ability).Items
	b.mu.Lock()
	defer b.mu.Unlock()
	reject := func(state, why string) (Outcome, error) {
		return Outcome{RequestID: in.RequestID, State: state, Reason: why, Revision: b.rev, Branch: []string{}, Missing: []string{}}, nil
	}
	if len(items) != 1 || !items[0].Supported {
		return reject("unsupported", "unavailable")
	}
	a := items[0]
	if !slices.Contains(a.Operations, in.Operation) {
		return reject("denied", "unregistered_operation")
	}
	if session != b.session || b.policies[a.ID].Revision != a.PolicyRevision {
		return reject("cancelled", "revoked")
	}
	scope := scopeKey{b.profile, b.session, a.ID, in.Operation, sha256.Sum256(in.Args), a.PolicyRevision}
	if b.denied[scope] {
		return reject("denied", "denied_by_session_cache")
	}
	now := b.now()
	for id, p := range b.requests {
		if now.After(p.until.Add(2 * time.Minute)) {
			delete(b.requests, id)
		}
	}
	if p := b.requests[in.RequestID]; p != nil {
		if p.scope != scope {
			return Outcome{}, errors.New("request id reused")
		}
		return b.evaluateLocked(p, a), nil
	}
	if len(b.requests) >= 2048 {
		return reject("failed", "no_turn")
	}
	token, err := NewToken()
	if err != nil {
		return Outcome{}, err
	}
	p := &pending{decision: make(chan struct{}), scope: scope, asked: map[string]bool{}, until: now.Add(120 * time.Second)}
	p.outcome = Outcome{RequestID: in.RequestID, ContinuationID: token, ExpiresAt: p.until.UnixMilli(), Branch: []string{}, Missing: []string{}, State: "pending_user"}
	b.requests[in.RequestID] = p
	return b.evaluateLocked(p, a), nil
}
func terminal(s string) bool { return s != "pending_user" && s != "pending_settings" }
func mustConfirm(a Ability, op string) bool {
	if a.AgentPolicy == "ask" {
		return true
	}
	switch a.ID {
	case "vision.camera", "vision.video", "screen.look", "screen.session", "video.watch", "realtime.voice", "location", "clipboard", "dial", "email", "app.open", "session.search", "call.incoming":
		return true
	}
	return slices.Contains([]string{"memory_search", "delete", "replace", "memory_delete", "self.memory.replace", "self.memory.remove", "self.alarm.add_alarm", "self.alarm.update_alarm", "self.alarm.delete_alarm", "self.alarm.clear_all_alarms"}, op)
}
func (b *PermissionBroker) evaluateLocked(p *pending, a Ability) Outcome {
	if !b.now().Before(p.until) {
		return b.finishLocked(p, "failed", "timeout")
	}
	if terminal(p.outcome.State) && p.outcome.State != "ready" {
		return p.outcome
	}
	if b.policies[a.ID].Revision != p.scope.PolicyRevision || p.scope.Session != b.session {
		return b.finishLocked(p, "cancelled", "revoked")
	}
	if b.denied[p.scope] {
		return b.finishLocked(p, "denied", "denied_by_session_cache")
	}
	if a.AgentPolicy == "off" {
		return b.finishLocked(p, "denied", "level_not_allowed")
	}
	if !a.Supported {
		return b.finishLocked(p, "unsupported", "unavailable")
	}
	_, p.outcome.Missing, p.outcome.Branch = bestBranch(a.Alternatives)
	// The existing one-shot capture executor owns the OS picker. A prompt
	// is not a grant. It can only be attempted after this exact task is approved.
	if a.ID == "screen.look" && p.scope.Operation == "capture" && slices.Equal(p.outcome.Missing, []string{"screenRecording"}) && b.grants["screenRecording"].State == "prompt" {
		if !p.confirmed {
			return b.finishLocked(p, "pending_user", "confirm")
		}
		p.outcome.Missing = []string{}
	}
	if len(p.outcome.Missing) > 0 {
		for _, k := range p.outcome.Missing {
			if p.asked[k] {
				return b.finishLocked(p, "pending_settings", "wait")
			}
		}
		return b.finishLocked(p, "pending_user", "os_denied")
	}
	if mustConfirm(a, p.scope.Operation) && !p.confirmed {
		return b.finishLocked(p, "pending_user", "confirm")
	}
	return b.finishLocked(p, "ready", "")
}

// AwaitDecision is used only by the original Go MCP call. The WebView
// returns consent, never a command or replacement parameters.
func (b *PermissionBroker) AwaitDecision(ctx context.Context, token string) (Outcome, error) {
	b.mu.Lock()
	p := b.lookupLocked(token)
	if p == nil {
		b.mu.Unlock()
		return Outcome{}, errors.New("unknown continuation")
	}
	done := p.decision
	b.mu.Unlock()
	if done != nil {
		select {
		case <-ctx.Done():
			_ = b.Cancel(ctx, token)
			return Outcome{}, ctx.Err()
		case <-time.After(60 * time.Second):
			b.mu.Lock()
			if !terminal(p.outcome.State) {
				b.finishLocked(p, "failed", "timeout")
			}
			b.mu.Unlock()
		case <-done:
		}
	}
	return b.Resume(ctx, token)
}
func (b *PermissionBroker) lookupLocked(token string) *pending {
	for _, p := range b.requests {
		if token != "" && p.outcome.ContinuationID == token {
			return p
		}
	}
	return nil
}
func (b *PermissionBroker) Resume(ctx context.Context, token string) (Outcome, error) {
	b.mu.Lock()
	p := b.lookupLocked(token)
	b.mu.Unlock()
	if p == nil {
		return Outcome{}, errors.New("unknown continuation")
	}
	items := b.List(ctx, 0, p.scope.Ability).Items
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.evaluateLocked(p, items[0]), nil
}
func (b *PermissionBroker) Cancel(ctx context.Context, token string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.lookupLocked(token)
	if p == nil {
		return errors.New("unknown continuation")
	}
	b.finishLocked(p, "cancelled", "cancelled")
	return nil
}
func (b *PermissionBroker) Resolve(ctx context.Context, r Resolution, trustedUI bool) (Outcome, error) {
	if !trustedUI {
		return Outcome{}, errors.New("user gesture required")
	}
	b.mu.Lock()
	p := b.requests[r.RequestID]
	if p == nil {
		b.mu.Unlock()
		return Outcome{}, errors.New("unknown request")
	}
	token := p.outcome.ContinuationID
	b.mu.Unlock()
	out, err := b.Resume(ctx, token)
	if err != nil || terminal(out.State) {
		return out, err
	}
	b.mu.Lock()
	if terminal(p.outcome.State) || (p.abort != nil && r.Action != "decline" && r.Action != "decline_session") || (p.asked[r.Key] && (r.Action == "request" || r.Action == "settings")) {
		out = p.outcome
		b.mu.Unlock()
		return out, nil
	}
	switch r.Action {
	case "decline", "decline_session":
		if r.Action == "decline_session" {
			b.denied[p.scope] = true
		}
		out = b.finishLocked(p, "denied", "dialog_denied")
		b.mu.Unlock()
		return out, nil
	case "confirm":
		if p.outcome.Reason != "confirm" || r.Key != "" {
			b.mu.Unlock()
			return Outcome{}, errors.New("unexpected confirmation")
		}
		p.confirmed = true
		b.mu.Unlock()
		return b.Resume(ctx, token)
	case "request", "settings":
		if !slices.Contains(p.outcome.Missing, r.Key) || action(b.grants[r.Key].Route) != r.Action || b.adapter == nil {
			b.mu.Unlock()
			return Outcome{}, errors.New("unexpected permission action")
		}
	default:
		b.mu.Unlock()
		return Outcome{}, errors.New("invalid action")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p.abort = cancel
	p.asked[r.Key] = true
	b.finishLocked(p, "pending_settings", "wait")
	b.mu.Unlock()
	var g GrantState
	if r.Action == "request" {
		g, err = b.adapter.Request(ctx, r.Key, r.RequestID)
	} else {
		var opened bool
		opened, err = b.adapter.OpenSettings(ctx, r.Key)
		if !opened && err == nil {
			err = errors.New("settings unavailable")
		}
	}
	b.mu.Lock()
	p.abort = nil
	if !terminal(p.outcome.State) {
		switch {
		case errors.Is(err, ErrNoTurn):
			b.finishLocked(p, "failed", "no_turn")
		case errors.Is(err, context.DeadlineExceeded):
			b.finishLocked(p, "failed", "timeout")
		case err != nil:
			b.finishLocked(p, "failed", "request_failed")
		case g.Reason == "timeout" || g.Reason == "no_turn" || g.Reason == "request_failed":
			b.finishLocked(p, "failed", g.Reason)
		case g.State == "denied" || g.State == "blocked" || g.Reason == "os_denied":
			b.finishLocked(p, "denied", "os_denied")
		}
	}
	b.mu.Unlock()
	b.Invalidate("request")
	return b.Resume(ctx, token)
}

// Discoverable does not consult OS grants. It is safe to use from MCP gates.
func (b *PermissionBroker) Discoverable(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.policies[id].Value != "off"
}
