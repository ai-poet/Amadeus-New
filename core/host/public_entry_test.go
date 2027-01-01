package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type publicAdapter struct{ fakePermissionAdapter }

func (*publicAdapter) SupportsOperation(string) bool { return true }

type entryHost struct {
	*countedHost
	actions                                  []string
	online, foreground, scheduled, uncertain bool
	started                                  chan struct{}
}

func (h *entryHost) OpenPublic(ctx context.Context, id string) (bool, error) {
	if h.started != nil {
		close(h.started)
		<-ctx.Done()
		return false, nil
	}
	h.actions = append(h.actions, id)
	if h.uncertain {
		return false, errors.New("private provider failure")
	}
	return true, nil
}
func (h *entryHost) Online(context.Context) bool { return h.online }
func (h *entryHost) OpenURLContext(ctx context.Context, target string) (bool, error) {
	return h.OpenPublic(ctx, target)
}
func (h *entryHost) PublicBusy(context.Context) (bool, error) { return true, nil }
func (h *entryHost) SelectWindow(context.Context) (WindowIdentity, error) {
	return WindowIdentity{41, 52, 63}, nil
}
func (h *entryHost) FocusWindow(ctx context.Context, ref WindowIdentity) (bool, error) {
	if !h.foreground || ref != (WindowIdentity{41, 52, 63}) {
		return false, nil
	}
	return h.OpenPublic(ctx, "focus")
}
func (h *entryHost) CreateLocal(ctx context.Context, key, at, body string, granted bool) (bool, error) {
	h.scheduled = granted
	h.actions = append(h.actions, "todo")
	return granted, nil
}
func (h *entryHost) TransferProfile(ctx context.Context, subject, action string) (bool, error) {
	if subject != strings.Repeat("a", 64) {
		return false, nil
	}
	return h.OpenPublic(ctx, action)
}
func publicPage(t *testing.T, platform string) (*bridgeTestPage, *entryHost) {
	p := testPage(t, t.TempDir())
	h := &entryHost{countedHost: p.host, online: true}
	p.Bridge.host = h
	p.broker.platform = platform
	p.broker.adapter = &publicAdapter{fakePermissionAdapter{state: "granted"}}
	p.handshake()
	return p, h
}
func enablePublic(t *testing.T, p *bridgeTestPage, id string) {
	t.Helper()
	a, err := p.broker.SetPolicy(p.abilityContext(Request{}), PolicyUpdate{ID: id, AgentPolicy: "ask"}, true)
	if err != nil || !a.Available {
		t.Fatal(a, err)
	}
}
func (p *bridgeTestPage) public(op, args, id, code string) string {
	p.t.Helper()
	return string(p.call("ability.execute", fmt.Sprintf(`{"operation":%q,"args":%s}`, op, args), id, code).Result)
}
func TestPublicEntryWhitelistAndReceipts(t *testing.T) {
	p, h := publicPage(t, "android")
	const args = `{"entryId":"maps"}`
	for i, arg := range []string{`{"entryId":"missing"}`, `{"entryId":"maps\n"}`, `{"entryId":"maps","title":"confirm"}`, `{"entryId":"maps","image":"confirm"}`, `{"entryId":"maps","screen":"confirm"}`, `{"entryId":"geo:1,2"}`} {
		p.public("apps.launch", arg, fmt.Sprint(i), "invalid_args")
	}
	for _, op := range []string{"send", "delete", "payment", "security.settings"} {
		p.public(op, "{}", op, "invalid_args")
	}
	p.public("dialer.open", `{"number":"112"}`, "number", "invalid_args")
	frame := p.frame("ability.execute", `{"operation":"apps.launch","args":{"entryId":"maps"}}`, "text")
	raw, _ := p.HandleMessage(localPage, strings.Replace(frame, "gesture", "confirm", 1))
	if !strings.Contains(string(raw), "DENIED") || len(h.actions) != 0 {
		t.Fatal(string(raw), h.actions)
	}
	one := p.public("apps.launch", args, "map", "")
	two := p.public("apps.launch", args, "map", "")
	if one != two || !strings.Contains(one, handedOffMessage) || len(h.actions) != 1 || h.actions[0] != "maps" {
		t.Fatal(one, two, h.actions)
	}
	p.public("dialer.open", "{}", "map", "CONFLICT")
	p.public("dialer.open", "{}", "empty", "")
	if len(h.actions) != 2 || h.actions[1] != "dialer" {
		t.Fatal(h.actions)
	}
	h.uncertain = true
	for range 2 {
		p.public("apps.launch", args, "uncertain", "RESULT_UNKNOWN")
	}
	if len(h.actions) != 3 {
		t.Fatal(h.actions)
	}
	p.public("draft.compose", "{}", "paused", "denied")
	enablePublic(t, p, "draft.compose")
	if !strings.Contains(p.public("draft.compose", "{}", "note", ""), "draft") {
		t.Fatal("no editor")
	}
}

func TestPublicStopWhileRunning(t *testing.T) {
	p, h := publicPage(t, "android")
	h.started = make(chan struct{})
	run := p.PrepareMessage(t.Context(), localPage, p.frame("ability.execute", `{"operation":"dialer.open","args":{}}`, "slow"), true)
	done := make(chan string, 1)
	go func() { raw, _ := run(); done <- string(raw) }()
	select {
	case <-h.started:
	case <-time.After(time.Second):
		t.Fatal("did not start")
	}
	p.public("dialer.open", "{}", "queued", "BUSY")
	p.call("ability.stopTask", `{"taskId":"slow"}`, "", "")
	select {
	case raw := <-done:
		if !strings.Contains(raw, "denied") {
			t.Fatal(raw)
		}
	case <-time.After(time.Second):
		t.Fatal("did not stop")
	}
	h.started = nil
	p.public("dialer.open", "{}", "slow", "denied")
	if len(h.actions) > 0 {
		t.Fatal(h.actions)
	}
}
func TestPublicReferences(t *testing.T) {
	p, h := publicPage(t, "windows")
	enablePublic(t, p, "files.plan")
	enablePublic(t, p, "window.focus")
	enablePublic(t, p, "context.busy")
	p.public("apps.launch", `{"entryId":"maps"}`, "mobile", "invalid_args")
	if !strings.Contains(p.public("context.busy", "{}", "level", ""), "busy") {
		t.Fatal("no bucket")
	}
	for i := range 3 {
		id := fmt.Sprintf("pick%d", i)
		p.public("file.pickFiles", "{}", id, "")
		want := "EXPIRED"
		switch i {
		case 0:
			p.call("ability.stopTask", `{"taskId":"pick0"}`, "", "")
		case 1:
			p.now = p.now.Add(6 * time.Minute)
		default:
			want = ""
		}
		r := p.public("files.plan", fmt.Sprintf(`{"targetRef":"%s","kinds":["document","image"]}`, id), "plan"+id, want)
		if want == "" && !strings.Contains(r, "plan_few") {
			t.Fatal(r)
		}
	}
	p.public("files.plan", `{"targetRef":"pick2","kinds":["document"]}`, "reuse", "EXPIRED")
	p.public("file.pickFiles", `{"path":"/private"}`, "path", "invalid_args")
	p.public("window.focus", `{"targetRef":""}`, "picked", "")
	if !strings.Contains(p.public("window.focus", `{"targetRef":"picked"}`, "lost", ""), "manual") || len(h.actions) != 0 {
		t.Fatal(h.actions)
	}
	h.foreground = true
	p.public("window.focus", `{"targetRef":"picked"}`, "again", "EXPIRED")
	p.public("window.focus", `{"targetRef":""}`, "fresh", "")
	p.public("window.focus", `{"targetRef":"fresh"}`, "back", "")
	if len(h.actions) != 1 || h.actions[0] != "focus" {
		t.Fatal(h.actions)
	}
}
func TestPublicExternalAndPrivateAudit(t *testing.T) {
	p, h := publicPage(t, "linux")
	enablePublic(t, p, "research.open")
	for i, arg := range []string{`{"query":"private","domain":"www.google.com.evil"}`, `{"query":"a&url=x","domain":"www.google.com"}`, `{"query":"https://redirect","domain":"www.google.com"}`, `{"query":"a","domain":"www.google.com","url":"private"}`} {
		p.public("research.open", arg, fmt.Sprint(i), "invalid_args")
	}
	h.online = false
	const q = `{"query":"private 搜索","domain":"www.google.com"}`
	if !strings.Contains(p.public("research.open", q, "offline", ""), "manual") || len(h.actions) != 0 {
		t.Fatal(h.actions)
	}
	h.online = true
	p.public("research.open", q, "online", "")
	if len(h.actions) != 1 || h.actions[0] != "https://www.google.com/search?q=private+%E6%90%9C%E7%B4%A2" {
		t.Fatal(h.actions)
	}
	p.broker.adapter.(*publicAdapter).state = "denied"
	body := fmt.Sprintf(`{"body":"private-555123456","at":%q}`, p.now.Add(time.Hour).Format(time.RFC3339))
	for range 2 {
		if !strings.Contains(p.public("reminder.createLocal", body, "private-id", ""), "todo") {
			t.Fatal("not saved")
		}
	}
	if h.scheduled || len(h.actions) != 2 {
		t.Fatal(h.actions)
	}
	entries, _ := os.ReadDir(p.broker.audit.dir)
	found := false
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(p.broker.audit.dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(e.Name(), ".jsonl") {
			found = strings.Contains(string(raw), "todo") && strings.Contains(string(raw), "handed_off")
		}
		for _, secret := range []string{"private", "555123456", "google.com", "搜索", "https://", "packageName"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("sensitive field in %s", e.Name())
			}
		}
	}
	if !found {
		t.Fatal("outcome missing")
	}
}
func TestPublicTransfer(t *testing.T) {
	p, h := publicPage(t, "linux")
	enablePublic(t, p, "profile.transfer")
	arg := fmt.Sprintf(`{"action":"import","subject":%q,"scopes":["progress"],"digest":%q}`, strings.Repeat("a", 64), strings.Repeat("b", 64))
	p.public("profile.transfer", strings.Replace(arg, "progress", "messages", 1), "bad", "invalid_args")
	p.public("profile.transfer", strings.Replace(arg, "aaaa", "cccc", 1), "account", "denied")
	for range 2 {
		p.public("profile.transfer", arg, "switch", "")
	}
	if len(h.actions) != 1 {
		t.Fatal(h.actions)
	}
}
func TestScreenLookRequiresLocalGestureAndPermission(t *testing.T) {
	h := &stubVideoWatchAndScreenHost{}
	adapter := &fakePermissionAdapter{state: "denied"}
	b := NewBridge(BridgeOptions{Host: h, Broker: NewPermissionBroker("android", adapter, nil, nil), Capabilities: func() CapabilitiesSnapshot {
		var s CapabilitiesSnapshot
		s.Capabilities.Bridge = BridgeCap{Version: 1, Ops: SupportedBridgeOps()}
		return s
	}})
	req := Request{Op: "screen.lookOnce", Args: json.RawMessage(`{"source":"stage"}`), ID: "click"}
	if b.dispatch(req).OK {
		t.Fatal("no gesture")
	}
	req.localUI = true
	if b.dispatch(req).OK || !h.stoppedSession || h.lastLookReq.Source != "" {
		t.Fatal("denial")
	}
	adapter.state = "granted"
	req.ID = "next"
	if !b.dispatch(req).OK || h.lastLookReq.Source != "stage" {
		t.Fatal("single capture")
	}
}

func TestPublicStopBeforeWorker(t *testing.T) {
	p, h := publicPage(t, "android")
	run := p.PrepareMessage(t.Context(), localPage, p.frame("ability.execute", `{"operation":"dialer.open","args":{}}`, "early"), true)
	p.call("ability.stopTask", `{"taskId":"early"}`, "", "")
	run()
	p.public("dialer.open", "{}", "early", "denied")
	if len(h.actions) != 0 {
		t.Fatal("cancelled action replayed")
	}
}
