package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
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
	Receipts map[string]actionReceipt `json:"receipts,omitempty"`
	Value    string
	Revision uint64
}
type scopeKey struct {
	Profile, Session, Ability, Operation string
	Scope                                [32]byte
	PolicyRevision                       uint64
}

const approvalLifetime = 120 * time.Second

type pending struct {
	public       bool
	recorded     bool
	scope        scopeKey
	outcome      Outcome
	asked        map[string]bool
	confirmed    bool
	consumed     bool
	rememberable bool
	decision     chan struct{}
	abort        context.CancelFunc
	until        time.Time
}
type PermissionBroker struct {
	account, backend                 string
	receipts                         map[string]actionReceipt
	audit                            abilityAudit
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
	observed                         map[string][]string
	remembered                       map[scopeKey]bool
	denied                           map[scopeKey]bool
	now                              func() time.Time
}

var _ Broker = (*PermissionBroker)(nil)

func NewPermissionBroker(platform string, adapter PermissionAdapter, supports func(string) bool, changed func(string, string)) *PermissionBroker {
	session, _ := NewToken()
	return &PermissionBroker{
		receipts: map[string]actionReceipt{}, platform: platform, adapter: adapter, supports: supports, changed: changed, now: time.Now, session: session, rev: 1,
		grants: map[string]GrantState{}, policies: map[string]policy{}, requests: map[string]*pending{},
		observed: map[string][]string{}, remembered: map[scopeKey]bool{}, denied: map[scopeKey]bool{},
	}
}

func (b *PermissionBroker) BeginSession(profile, dir string) error {
	return b.BeginBackendSession(profile, dir, "", "")
}

// Switch the trusted profile, backend and its journal under one lock.
func (b *PermissionBroker) BeginBackendSession(profile, dir, mode, endpoint string) (err error) {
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
	b.account = ""
	b.backend = digest(mode, endpoint)
	clear(b.receipts)
	b.rev++
	for _, p := range b.requests {
		b.finishLocked(p, "cancelled", "revoked")
	}
	clear(b.requests)
	clear(b.denied)
	clear(b.remembered)
	clear(b.policies)
	b.audit = abilityAudit{dir: dir}
	b.audit.rotate(b.now())
	b.path = ""
	if dir == "" {
		return nil
	}
	b.path = filepath.Join(dir, fmt.Sprintf("agent-policy-%x.json", sha256.Sum256([]byte(profile))))
	root, err := os.OpenRoot(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	policies, err := readPolicies(root, filepath.Base(b.path), b.now().UnixMilli())
	if err != nil {
		return err
	}
	b.restoreReceipts(policies[receiptSlot].Receipts)
	delete(policies, receiptSlot)
	b.policies = policies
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
		if slices.Contains(p.outcome.Branch, key) {
			b.finishLocked(p, "cancelled", "revoked")
		}
	}
}
func (b *PermissionBroker) finishLocked(p *pending, state, reason string) Outcome {
	b.recordLocked(p, state)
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
	d := catalog.Items[slices.IndexFunc(catalog.Items, func(d definition) bool { return d.ID == u.ID })]
	supported, reason := b.supportedOps(ctx, d)
	b.mu.Lock()
	prev := b.policies[u.ID]
	if b.policyUnavailable || session != b.session || prev.Revision != u.IfPolicyRevision || a.PolicyRevision != prev.Revision {
		b.mu.Unlock()
		return Ability{}, errStalePolicy
	}
	next := policy{Value: u.AgentPolicy, Revision: prev.Revision + 1}
	action, writing := ctx.Value(actionKey{}).(actionContext)
	if ctx.Err() != nil || (writing && (action.session != session || b.receipts[action.key].State != "executing")) {
		b.mu.Unlock()
		return Ability{}, errors.New("expired policy request")
	}
	b.policies[u.ID] = next
	change := policyChange{ability: u.ID, revision: prev.Revision}
	if writing {
		// Commit the exact public result and the policy revision together.
		a = b.projectLocked(d, supported, reason, b.rev+1)
		row := b.receipts[action.key]
		change.key, change.before = action.key, row
		row.State = "committed"
		row.Result, _ = json.Marshal(a)
		change.after = row
	}
	var saveErr error
	if b.path != "" {
		saveErr = b.saveLocked(ctx, change)
	}
	if saveErr != nil {
		if prev.Value == "" {
			delete(b.policies, u.ID)
		} else {
			b.policies[u.ID] = prev
		}
		b.mu.Unlock()
		if errors.Is(saveErr, errStalePolicy) {
			return Ability{}, errStalePolicy
		}
		return Ability{}, errors.New("policy save failed")
	}
	if writing {
		b.receipts[action.key] = change.after
	}
	b.rev++
	for k := range b.remembered {
		if k.Ability == u.ID {
			delete(b.remembered, k)
		}
	}
	for _, p := range b.requests {
		if p.scope.Ability == u.ID {
			b.finishLocked(p, "cancelled", "revoked")
		}
	}
	b.mu.Unlock()
	diag.Info("permission", "policy_changed")
	if b.changed != nil {
		b.changed(u.ID, "policy")
	}
	if writing {
		return a, nil
	}
	return b.List(ctx, 0, u.ID).Items[0], nil
}
func (b *PermissionBroker) Prepare(ctx context.Context, in Invocation) (Outcome, error) {
	// Summary validates fields and obtains the same pending task for its
	// consent card and its subsequent read. No other action reuses a request.
	return b.prepare(ctx, in, in.Ability == "device.summary" && in.Operation == "read")
}
func (b *PermissionBroker) prepare(ctx context.Context, in Invocation, reuse bool) (Outcome, error) {
	in.Args = bytes.Clone(bytes.TrimSpace(in.Args))
	if len(in.Args) == 0 {
		in.Args = json.RawMessage("{}")
	}
	if len(in.Args) > 65536 || in.Args[0] != '{' || !json.Valid(in.Args) || in.RequestID == "" || len(in.RequestID) > 128 || in.Ability == "" || in.Operation == "" {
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
	if len(items) != 1 {
		return reject("unsupported", "unavailable")
	}
	if !items[0].Supported {
		return reject("unsupported", items[0].Reason)
	}
	a := items[0]
	if !slices.Contains(a.Operations, in.Operation) {
		return reject("denied", "unregistered_operation")
	}
	if a.Policy == "off" {
		return reject("denied", "level_not_allowed")
	}
	if a.Reason == "feature_disabled" && in.Operation != "try" {
		return reject("denied", a.Reason)
	}
	if !slices.Contains(a.EffectiveOps, in.Operation) {
		return reject("unsupported", "missing_operation")
	}
	if ctx.Err() != nil || session != b.session || b.policies[a.ID].Revision != a.PolicyRevision {
		return reject("cancelled", "revoked")
	}
	canonical, _ := json.Marshal(in.Args)
	scope := scopeKey{b.profile, b.session, a.ID, in.Operation, sha256.Sum256(canonical), a.PolicyRevision}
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
		if p.consumed {
			return Outcome{}, ErrConsumed
		}
		if !reuse || p.scope != scope {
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
	p := &pending{rememberable: canRemember(in, a), decision: make(chan struct{}), scope: scope, asked: map[string]bool{}, until: now.Add(approvalLifetime)}
	p.outcome = Outcome{RequestID: in.RequestID, ContinuationID: token, ExpiresAt: p.until.UnixMilli(), Branch: []string{}, Missing: []string{}, State: "pending_user"}
	b.requests[in.RequestID] = p
	return b.evaluateLocked(p, a), nil
}

// The only reusable scope is this app's own player at the exact volume.
// Neither a URL nor a caller-supplied package name proves app identity.
func canRemember(in Invocation, a Ability) bool {
	if a.Policy != "on" || in.Ability != "volume" || in.Operation != "self.audio_speaker.set_volume" {
		return false
	}
	var values map[string]int
	if json.Unmarshal(in.Args, &values) != nil || len(values) != 1 {
		return false
	}
	v, ok := values["volume"]
	return ok && v >= 0 && v <= 100 && bytes.Equal(in.Args, []byte(fmt.Sprintf(`{"volume":%d}`, v)))
}

var ErrConsumed = errors.New("approval already consumed")

// ConsumeApproved is the last check before handing the frozen target to a
// provider. Reading a ready Outcome alone does not consume or execute it.
func (b *PermissionBroker) ConsumeApproved(ctx context.Context, token string, in Invocation) error {
	_, err := b.consumeApproved(ctx, token, in)
	return err
}
func (b *PermissionBroker) consumeApproved(ctx context.Context, token string, in Invocation) (Outcome, error) {
	args := bytes.TrimSpace(in.Args)
	if len(args) == 0 {
		args = []byte("{}")
	}
	canonical, err := json.Marshal(json.RawMessage(args))
	if err != nil {
		return Outcome{}, err
	}
	hash := sha256.Sum256(canonical)
	out, err := b.Resume(ctx, token)
	if err != nil {
		return Outcome{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.requests[in.RequestID]
	if p == nil || token == "" || p.outcome.ContinuationID != token || p.scope.Ability != in.Ability || p.scope.Operation != in.Operation || p.scope.Scope != hash {
		return Outcome{}, errors.New("approval mismatch")
	}
	if p.consumed {
		return Outcome{}, ErrConsumed
	}
	if ctx.Err() != nil || out.State != "ready" || p.outcome.State != "ready" || p.scope.Session != b.session || b.denied[p.scope] || p.scope.PolicyRevision != b.policies[in.Ability].Revision || !b.now().Before(p.until) {
		return Outcome{}, errors.New("approval revoked")
	}
	p.consumed = true
	if !p.public {
		b.recordLocked(p, "handed_off")
	}
	return out, nil
}
func terminal(s string) bool { return s != "pending_user" && s != "pending_settings" }
func mustConfirm(a Ability, op string) bool {
	if _, public := publicEntries[op]; public || a.AgentPolicy == "ask" || a.Risk == "high" {
		return true
	}
	switch a.ID {
	case "vision.camera", "vision.video", "screen.look", "screen.session", "video.watch", "realtime.voice", "location", "clipboard", "dial", "email", "app.open", "session.search", "call.incoming":
		return true
	}
	return slices.Contains([]string{"self.audio_speaker.set_volume", "create", "reminder.createLocal", "file.pickFiles", "alarm.sync", "memory_search", "delete", "replace", "memory_delete", "self.memory.replace", "self.memory.remove", "self.alarm.add_alarm", "self.alarm.update_alarm", "self.alarm.delete_alarm", "self.alarm.clear_all_alarms"}, op)
}
func (b *PermissionBroker) evaluateLocked(p *pending, a Ability) Outcome {
	if p.consumed {
		return b.finishLocked(p, "failed", "consumed")
	}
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
		return b.finishLocked(p, "unsupported", a.Reason)
	}
	if a.Reason == "feature_disabled" && p.scope.Operation != "try" {
		return b.finishLocked(p, "denied", a.Reason)
	}
	if !slices.Contains(a.EffectiveOps, p.scope.Operation) {
		return b.finishLocked(p, "unsupported", "missing_operation")
	}
	_, p.outcome.Missing, p.outcome.Branch = bestBranch(a.Alternatives)
	// The existing one-shot capture executor owns the OS picker. A prompt
	// is not a grant. It can only be attempted after this exact task is approved.
	if a.ID == "screen.look" && (p.scope.Operation == "capture" || p.scope.Operation == "screen.lookOnce") && slices.Equal(p.outcome.Missing, []string{"screenRecording"}) && b.grants["screenRecording"].State == "prompt" {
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
	if mustConfirm(a, p.scope.Operation) && !p.confirmed && !(p.rememberable && b.remembered[p.scope]) {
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
	if p.consumed {
		b.mu.Unlock()
		return Outcome{}, ErrConsumed
	}
	decline := r.Action == "decline" || r.Action == "decline_session"
	if terminal(p.outcome.State) && !(p.outcome.State == "ready" && decline) {
		b.mu.Unlock()
		return Outcome{}, errors.New("request already resolved")
	}
	// Refusal wins even if a parallel OS callback has just granted access.
	if decline {
		delete(b.remembered, p.scope)
		if r.Action == "decline_session" {
			b.denied[p.scope] = true
		}
		out := b.finishLocked(p, "denied", "dialog_denied")
		b.mu.Unlock()
		return out, nil
	}
	token := p.outcome.ContinuationID
	b.mu.Unlock()
	out, err := b.Resume(ctx, token)
	if err != nil || terminal(out.State) {
		return out, err
	}
	b.mu.Lock()
	if ctx.Err() != nil || p.scope.Session != b.session || !b.now().Before(p.until) {
		b.mu.Unlock()
		return Outcome{}, errors.New("expired permission request")
	}
	if terminal(p.outcome.State) || p.abort != nil || (p.asked[r.Key] && (r.Action == "request" || r.Action == "settings")) {
		out = p.outcome
		b.mu.Unlock()
		return out, nil
	}
	switch r.Action {
	case "confirm", "confirm_session":
		if r.Action == "confirm_session" && !p.rememberable {
			b.mu.Unlock()
			return Outcome{}, errors.New("session approval not allowed")
		}
		if p.outcome.Reason != "confirm" || r.Key != "" {
			b.mu.Unlock()
			return Outcome{}, errors.New("unexpected confirmation")
		}
		if p.confirmed {
			b.mu.Unlock()
			return Outcome{}, errors.New("request already resolved")
		}
		p.confirmed = true
		if r.Action == "confirm_session" {
			b.remembered[p.scope] = true
		}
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
	for _, d := range catalog.Items {
		if d.ID == id {
			return !d.ManualOnly && slices.Contains(d.Platforms, b.platform) && b.policies[id].Value != "off" && (b.policies[id].Value != "" || d.AgentPolicy != "off")
		}
	}
	return false
}
