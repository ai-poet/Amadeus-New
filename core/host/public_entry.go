package host

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Closed set of primitives. An entry's target is compiled here, never taken
// from the caller, a page title, a tool result or a capture.
type PublicEntry struct {
	ID, Ability, Operation, Platforms, Kind, Risk, Target, Verify string
}

const nativePlatforms = "android ios linux macos windows"

var publicEntries = map[string]PublicEntry{
	"apps.launch":          {"maps", "app.open", "apps.launch", "android", "open", "low", "geo:0,0?q=", "foreground-handler"},
	"dialer.open":          {"dialer", "dial", "dialer.open", "android", "open", "low", "tel:", "action-dial"},
	"research.open":        {"search", "research.open", "research.open", nativePlatforms, "external", "high", "https://www.google.com/search?q=", "exact-https-host"},
	"draft.compose":        {"note", "draft.compose", "draft.compose", nativePlatforms, "draft", "low", "local", "isolated-editor"},
	"context.busy":         {"busy", "context.busy", "context.busy", "linux macos windows", "read", "read", "local", "bucket"},
	"window.focus":         {"window", "window.focus", "window.focus", "windows", "open", "low", "selected", "pid-window-generation"},
	"file.pickFiles":       {"files", "file.pickFiles", "file.pickFiles", "linux macos windows", "read", "low", "picker", "selection"},
	"files.plan":           {"plan", "files.plan", "files.plan", "linux macos windows", "draft", "low", "local", "unexpired-selection"},
	"reminder.createLocal": {"todo", "reminder.local", "reminder.createLocal", nativePlatforms, "draft", "low", "local", "notification-grant"},
	"profile.transfer":     {"transfer", "profile.transfer", "profile.transfer", nativePlatforms, "transfer", "high", "local", "profile-and-digest"},
}

type PublicBackend interface {
	Online(context.Context) bool
	OpenPublic(context.Context, string) (bool, error)
	OpenURLContext(context.Context, string) (bool, error)
	PublicBusy(context.Context) (bool, error)
	CreateLocal(context.Context, string, string, string, bool) (bool, error)
	TransferProfile(context.Context, string, string) (bool, error)
}
type WindowIdentity struct{ Window, PID, Created uint64 }
type WindowBackend interface {
	SelectWindow(context.Context) (WindowIdentity, error)
	FocusWindow(context.Context, WindowIdentity) (bool, error)
}
type publicArgs struct {
	EntryID   string
	Domain    string
	Query     string
	At        string
	Body      string
	TargetRef string
	Kinds     []string
	Action    string
	Subject   string
	Scopes    []string
	Digest    string
}

var publicFields = map[string]map[string]string{
	"apps.launch": {"entryId": "string"},
	"dialer.open": {}, "draft.compose": {}, "context.busy": {}, "file.pickFiles": {},
	"research.open":        {"domain": "string", "query": "string"},
	"window.focus":         {"targetRef": "string"},
	"files.plan":           {"targetRef": "string", "kinds": "strings"},
	"reminder.createLocal": {"at": "string", "body": "string"},
	"profile.transfer":     {"action": "string", "subject": "string", "scopes": "strings", "digest": "string"},
}
var queryText = regexp.MustCompile(`^[\p{L}\p{N}\p{M} +_-]{1,100}$`)
var hexDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func (q *publicArgs) valid(e PublicEntry, raw json.RawMessage, now time.Time) bool {
	if !validFields(raw, publicFields[e.Operation]) || json.Unmarshal(raw, q) != nil {
		return false
	}
	switch e.Operation {
	case "apps.launch":
		return q.EntryID == e.ID
	case "research.open":
		return q.Domain == "www.google.com" && strings.TrimSpace(q.Query) != "" && queryText.MatchString(q.Query)
	case "reminder.createLocal":
		t, err := time.Parse(time.RFC3339, q.At)
		return err == nil && t.After(now) && t.Before(now.AddDate(1, 0, 0)) && strings.TrimSpace(q.Body) != "" && utf8.RuneCountInString(q.Body) <= 400 && strings.IndexFunc(q.Body, unicode.IsControl) < 0
	case "files.plan":
		if len(q.Kinds) < 1 || len(q.Kinds) > 32 || !identifier.MatchString(q.TargetRef) {
			return false
		}
		for _, k := range q.Kinds {
			if !slices.Contains([]string{"image", "audio", "document", "other"}, k) {
				return false
			}
		}
	case "window.focus":
		return q.TargetRef == "" || identifier.MatchString(q.TargetRef)
	case "profile.transfer":
		if (q.Action != "export" && q.Action != "import") || !hexDigest.MatchString(q.Subject) || !hexDigest.MatchString(q.Digest) || len(q.Scopes) == 0 || len(q.Scopes) > 5 {
			return false
		}
		for i, k := range q.Scopes {
			if !slices.Contains([]string{"notes", "persona", "gallery", "progress", "settings"}, k) || slices.Contains(q.Scopes[:i], k) {
				return false
			}
		}
	}
	return true
}

// All references are page-local, single-use, and contain no names or paths.
type publicRef struct {
	id, op         string
	policyRevision uint64
	until          time.Time
	window         WindowIdentity
}
type publicTask struct {
	id     string
	cancel context.CancelFunc
}

func (b *Bridge) stopTask(p *bridgePage, raw json.RawMessage) Response {
	var q struct{ TaskID string }
	if json.Unmarshal(raw, &q) != nil || !identifier.MatchString(q.TaskID) {
		return errResp("invalid_args", "任务无效")
	}
	b.v2.Lock()
	defer b.v2.Unlock()
	if p.task != nil && p.task.id == q.TaskID {
		p.task.cancel()
	}
	if p.ref.id == q.TaskID {
		p.ref = publicRef{}
	}
	return success(true)
}

// Only the trusted main-window confirmation button may enter this path.
// Reserve the task on arrival, before dispatch to a worker, so Stop cannot
// overtake it and a second click cannot queue behind an in-flight action.
func (b *Bridge) executePublic(req Request) Response {
	var in struct {
		Operation string
		Args      json.RawMessage
	}
	denied := errResp("denied", "请在本机确认操作")
	h, ok := b.host.(PublicBackend)
	if !ok || !req.localUI || req.remote || req.page == nil || req.ctx == nil || req.ctx.Value(actionKey{}) == nil || json.Unmarshal(req.Args, &in) != nil {
		return denied
	}
	e, ok := publicEntries[in.Operation]
	var q publicArgs
	if !ok || !slices.Contains(strings.Fields(e.Platforms), b.broker.platform) || !q.valid(e, in.Args, b.nowFn()) {
		return errResp("invalid_args", "入口或范围无效")
	}
	ctx, cancel := context.WithCancel(b.abilityContext(req))
	defer cancel()
	// Use a separate authorization id so a pending request cannot be substituted
	// for a business receipt. Confirmation is for exactly the decoded arguments.
	inv := Invocation{opaqueID(), e.Ability, e.Operation, in.Args}
	br := b.broker
	out, err := br.Prepare(ctx, inv)
	if err != nil || out.State != "pending_user" || out.Reason != "confirm" {
		return denied
	}
	out, err = br.Resolve(ctx, Resolution{RequestID: inv.RequestID, Action: "confirm"}, req.localUI)
	if err != nil || out.State != "ready" {
		return denied
	}
	br.mu.Lock()
	grant := br.requests[inv.RequestID]
	if grant != nil {
		grant.public = true
	}
	br.mu.Unlock()
	if grant == nil || br.ConsumeApproved(ctx, out.ContinuationID, inv) != nil {
		return denied
	}
	br.mu.Lock()
	if grant.outcome.State != "ready" || br.session != grant.scope.Session {
		cancel()
	} else {
		grant.abort = cancel
	}
	br.mu.Unlock()
	result := "failed"
	defer func() {
		br.mu.Lock()
		defer br.mu.Unlock()
		grant.abort = nil
		if grant.scope.Session == br.session {
			br.recordLocked(grant, result)
		}
	}()
	if ctx.Err() != nil {
		return denied
	}
	state := "committed"
	var opened bool
	switch e.Operation {
	case "apps.launch", "dialer.open":
		opened, err = h.OpenPublic(ctx, e.ID)
	case "research.open":
		if h.Online(ctx) && ctx.Err() == nil {
			opened, err = h.OpenURLContext(ctx, e.Target+url.QueryEscape(q.Query))
		}
	case "context.busy":
		var busy bool
		busy, err = h.PublicBusy(ctx)
		result = "idle"
		if busy {
			result = "busy"
		}
	case "draft.compose":
		result = "draft"
	case "reminder.createLocal":
		keys := []string{"notification.post"}
		if br.platform == "android" {
			keys = append(keys, "notification.channel")
		}
		grants, probeErr := br.ProbeMany(ctx, keys)
		enabled := probeErr == nil && len(grants.Items) == len(keys)
		for _, g := range grants.Items {
			enabled = enabled && g.SystemStatus == "ready" && (g.State == "granted" || g.State == "not-gated")
		}
		if ctx.Err() != nil {
			return denied
		}
		var scheduled bool
		scheduled, err = h.CreateLocal(ctx, req.ctx.Value(actionKey{}).(actionContext).key, q.At, q.Body, enabled)
		result = "todo"
		if scheduled {
			result = "scheduled"
		}
	case "profile.transfer":
		var verified bool
		verified, err = h.TransferProfile(ctx, q.Subject, q.Action)
		if err == nil && !verified {
			return denied
		}
		result = "verified"
	case "window.focus", "file.pickFiles", "files.plan":
		p := req.page
		w, _ := h.(WindowBackend)
		if e.Operation == "window.focus" && w == nil {
			return denied
		}
		if q.TargetRef == "" {
			ref := publicRef{id: req.ID, op: e.Operation, policyRevision: grant.scope.PolicyRevision, until: b.nowFn().Add(5 * time.Minute)}
			if w != nil && e.Operation == "window.focus" {
				ref.until = b.nowFn().Add(2 * time.Hour)
				ref.window, err = w.SelectWindow(ctx)
				if err != nil || ref.window.Window == 0 || ref.window.PID == 0 || ref.window.Created == 0 {
					return denied
				}
			}
			b.v2.Lock()
			if ctx.Err() == nil {
				p.ref = ref
			}
			b.v2.Unlock()
			result = "selected"
		} else {
			b.v2.Lock()
			ref := p.ref
			if q.TargetRef == ref.id {
				p.ref = publicRef{}
			}
			b.v2.Unlock()
			expected := "file.pickFiles"
			if e.Operation == "window.focus" {
				expected = e.Operation
			}
			br.mu.Lock()
			changed := br.policies[expected].Revision != ref.policyRevision
			br.mu.Unlock()
			if changed || ref.id != q.TargetRef || ref.op != expected || !b.nowFn().Before(ref.until) {
				return errResp("EXPIRED", "请重新选择")
			}
			if expected == "window.focus" {
				opened, err = w.FocusWindow(ctx, ref.window)
			} else {
				result = "plan_one"
				if len(q.Kinds) > 1 {
					result = "plan_few"
				}
				if len(q.Kinds) > 10 {
					result = "plan_many"
				}
			}
		}
	}
	if err != nil {
		result = "failed"
		return uncertain()
	}
	if opened {
		state = "handedOff"
		result = "handed_off"
	} else if result == "failed" {
		result = "manual"
	}
	if ctx.Err() != nil && !opened && result != "scheduled" && result != "todo" {
		result = "cancelled"
		return denied
	}
	flags := map[string]string{"state": state, "outcome": result}
	if opened {
		flags["message"] = handedOffMessage
	}
	return success(flags)
}
