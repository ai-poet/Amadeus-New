package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBridgeSharedEnvelope(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/fixtures/bridge.v2.cases.json")
	var cases []struct {
		Name, Raw string
		Valid     bool
	}
	if err != nil || json.Unmarshal(raw, &cases) != nil || len(cases) < 20 {
		t.Fatal(err)
	}
	for _, tc := range cases {
		_, err := ParseEnvelopeV2([]byte(tc.Raw))
		if (err == nil) != tc.Valid {
			t.Errorf("%s: %v", tc.Name, err)
		}
	}
	for _, raw := range []string{cases[0].Raw + strings.Repeat(" ", MaxBridgeFrame), strings.Replace(cases[0].Raw, "m17", "\xff", 1)} {
		if _, err := ParseEnvelopeV2([]byte(raw)); err == nil {
			t.Fatal("invalid encoding/size")
		}
	}
}

type countedHost struct {
	fakeBackend
	calls atomic.Int32
}

func (h *countedHost) OpenURL(s string) (bool, error) {
	h.calls.Add(1)
	return h.fakeBackend.OpenURL(s)
}
func (h *countedHost) Notify(req NotifyRequest) (bool, error) {
	h.calls.Add(1)
	return h.fakeBackend.Notify(req)
}

type bridgeTestPage struct {
	*Bridge
	t     *testing.T
	host  *countedHost
	now   time.Time
	epoch string
	seq   int64
}

const localPage = "http://127.0.0.1:8921"

func testPage(t *testing.T, dir string) *bridgeTestPage {
	t.Helper()
	p := &bridgeTestPage{t: t, now: time.Now(), host: &countedHost{}}
	p.host.shown = true
	p.host.caps.Capabilities.Bridge = BridgeCap{Version: 1, Ops: SupportedBridgeOps()}
	broker := NewPermissionBroker("android", &fakePermissionAdapter{state: "granted"}, nil, nil)
	broker.now = func() time.Time { return p.now }
	if err := broker.BeginSession("person", dir); err != nil {
		t.Fatal(err)
	}
	p.Bridge = NewBridge(BridgeOptions{Broker: broker, Host: p.host, Role: "main", Ticket: "local", UIProof: "gesture", Now: broker.now})
	p.directoryFor("alice")
	return p
}
func (p *bridgeTestPage) directoryFor(account string) {
	raw, ok := p.HandleMessage(localPage, `{"id":"caps","op":"system.capabilities","ticket":"local","account":"`+account+`"}`)
	var res struct{ Result CapabilitiesSnapshot }
	if !ok || json.Unmarshal(raw, &res) != nil || res.Result.Capabilities.Bridge.Epoch == "" {
		p.t.Fatalf("directory %s", raw)
	}
	p.epoch = res.Result.Capabilities.Bridge.Epoch
}
func (p *bridgeTestPage) frame(op, payload, id string) string {
	p.seq++
	f := EnvelopeV2{V: 2, ID: opaqueID(), Epoch: p.epoch, Seq: p.seq, TS: p.now.UnixMilli(), Kind: "request", Capability: operations[op].Capability, Op: op, TraceID: "trace", TTL: 5000, Ticket: "local", UIProof: "gesture", RequestID: id, Payload: json.RawMessage(payload)}
	raw, err := json.Marshal(f)
	if err != nil {
		p.t.Fatal(err)
	}
	return string(raw)
}
func (p *bridgeTestPage) call(op, payload, id, code string) EnvelopeV2 {
	p.t.Helper()
	req := p.frame(op, payload, id)
	raw, ok := p.HandleMessage(localPage, req)
	f, err := ParseEnvelopeV2(raw)
	if !ok || err != nil || f.Kind != "response" || !strings.Contains(req, f.ReplyTo) || f.Error != nil && f.Error.Code != code || f.Error == nil && code != "" {
		p.t.Fatalf("op=%s want=%s got=%s err=%v", op, code, raw, err)
	}
	return f
}
func (p *bridgeTestPage) handshake() {
	for _, op := range []string{"bridge.negotiate", "bridge.ready", "bridge.ack"} {
		p.call(op, "{}", "", "")
	}
}
func TestBridgeNegotiationAndDeadlines(t *testing.T) {
	p := testPage(t, t.TempDir())
	p.call("notify", `{"body":"no"}`, "wrong", "DENIED")
	p.call("bridge.ack", "{}", "", "DENIED")
	p.call("bridge.negotiate", "{}", "", "")
	p.now = p.now.Add(3 * time.Second)
	p.call("bridge.ready", "{}", "", "EXPIRED")
	old := p.epoch
	p.ResetReady()
	p.directoryFor("alice")
	if old == p.epoch {
		t.Fatal("epoch reused")
	}
	p.handshake()
	for _, raw := range []string{strings.Replace(p.frame("notify", `{"body":"hi"}`, "a"), "local", "wrong", 1), strings.Replace(p.frame("notify", `{"body":"hi"}`, "a"), p.epoch, old, 1), p.frame("notify", `{"body":"hi"}`, ""), `{"v":1,"id":"x","op":"notify","args":{"body":"test"}}`, `{"id":"x","op":"notify","args":{"body":"test"}}`} {
		if _, ok := p.HandleMessage(localPage, raw); ok {
			t.Fatal(raw)
		}
	}
	req := p.frame("notify", `{"body":"hello"}`, "biz")
	if _, ok := p.PrepareMessage(t.Context(), localPage, req, false)(); ok {
		t.Fatal("subframe")
	}
	if _, ok := p.HandleMessage("https://remote.test", req); ok {
		t.Fatal("other origin")
	}
	run := p.PrepareMessage(t.Context(), localPage, req, true)
	p.now = p.now.Add(6 * time.Second)
	if raw, _ := run(); !strings.Contains(string(raw), "EXPIRED") {
		t.Fatal(string(raw))
	}
	if raw, _ := p.HandleMessage(localPage, req); !strings.Contains(string(raw), "REPLAY") {
		t.Fatal(string(raw))
	}
	if p.host.calls.Load() != 0 {
		t.Fatal("executed denied action")
	}
	f := EnvelopeV2{Op: "ability.list", TTL: 10000}
	if f.deadline(p.now, p.now.Add(time.Second), p.now.Add(500*time.Millisecond)).Sub(p.now) != 500*time.Millisecond || f.deadline(p.now).Sub(p.now) != 5*time.Second {
		t.Fatal("budget")
	}
}
func (p *bridgeTestPage) approveNotify(id, title, body string) {
	raw, _ := json.Marshal(Invocation{id, "notify.send", "self.phone.notify", json.RawMessage(`{"body":"` + body + `","title":"` + title + `"}`)})
	p.call("ability.prepare", string(raw), "", "")
	r := p.call("ability.resolve", `{"requestId":"`+id+`","key":"","action":"confirm"}`, "", "")
	if !strings.Contains(string(r.Result), `"state":"ready"`) {
		p.t.Fatal(string(r.Result))
	}
}

func TestBridgeReceiptRestartAndIdentity(t *testing.T) {
	dir := t.TempDir()
	p := testPage(t, dir)
	p.handshake()
	p.approveNotify("n", "hi", "secret")
	one := p.call("notify", `{"title":"hi","body":"secret"}`, "n", "")
	two := p.call("notify", `{"body":"secret","title":"hi"}`, "n", "")
	if string(one.Result) != string(two.Result) || !strings.Contains(string(one.Result), handedOffMessage) || p.host.calls.Load() != 1 {
		t.Fatal("duplicate")
	}
	p.call("notify", `{"body":"changed"}`, "n", "CONFLICT")
	p.call("openUrl", `{"url":"https://example.com/"}`, "url", "")
	p.call("openUrl", `{"url":"https://example.org/"}`, "url", "CONFLICT")
	p.call("ability.setPolicy", `{"id":"location","agentPolicy":"off","ifPolicyRevision":0}`, "policy", "")
	p.call("openUrl", `{"url":"invalid"}`, "refused", "denied")
	p.approveNotify("lost", "Amadeus", "other")
	p.host.failErr = errors.New("provider disconnected")
	p.call("notify", `{"body":"other"}`, "lost", "RESULT_UNKNOWN")
	data, _ := os.ReadFile(p.broker.path)
	if strings.Contains(string(data), "secret") || strings.Contains(string(data), "example.com") {
		t.Fatal("retained content")
	}
	if err := os.WriteFile(p.broker.path+".tmp", []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	q := testPage(t, dir)
	q.handshake()
	q.call("notify", `{"body":"secret","title":"hi"}`, "n", "")
	q.call("ability.setPolicy", `{"id":"location","agentPolicy":"off","ifPolicyRevision":0}`, "policy", "")
	if q.host.calls.Load() != 0 || q.broker.Discoverable("location") {
		t.Fatal("lost commit")
	}
	result := q.call("bridge.receipt", `{"op":"notify","requestId":"n"}`, "", "")
	if !strings.Contains(string(result.Result), "handedOff") {
		t.Fatal(result)
	}
	q.call("bridge.receipt", `{"op":"notify","requestId":"n","args":{"body":"different"}}`, "", "CONFLICT")
	q.directoryFor("bob")
	q.handshake()
	q.call("bridge.receipt", `{"op":"notify","requestId":"n"}`, "", "RESULT_UNKNOWN")
	q.approveNotify("n", "hi", "secret")
	q.call("notify", `{"body":"secret","title":"hi"}`, "n", "")
	q.directoryFor("alice")
	q.handshake()
	q.now = q.now.Add(25 * time.Hour)
	q.approveNotify("n", "hi", "secret")
	q.call("notify", `{"body":"secret","title":"hi"}`, "n", "")
	q.call("notify", `{"body":"other"}`, "lost", "RESULT_UNKNOWN")
	if q.host.calls.Load() != 2 || retention("memory.delete") != 7*24*time.Hour {
		t.Fatal("retention")
	}
}
func TestBridgeQueueAndSnapshot(t *testing.T) {
	p := testPage(t, t.TempDir())
	p.handshake()
	var events [][]byte
	p.send = func(raw []byte) { events = append(events, raw) }
	snap := p.call("bridge.subscribe", "{}", "", "")
	var r struct {
		SubscriptionID string
		HighWater      int64
		Snapshot       AbilityList
	}
	if json.Unmarshal(snap.Result, &r) != nil || len(r.Snapshot.Items) != 39 {
		t.Fatal("snapshot")
	}
	t.Log("snapshot bytes", len(snap.Result))
	p.EmitEvent("ability.changed", nil)
	if len(events) != 1 {
		t.Fatal("delta before ack")
	}
	p.call("bridge.confirm", `{"subscriptionId":"`+r.SubscriptionID+`","highWater":0}`, "", "")
	if len(events) != 3 || !strings.Contains(string(events[1]), `"revision":1`) {
		t.Fatal("lost delta")
	}
	snap = p.call("bridge.subscribe", "{}", "", "")
	if json.Unmarshal(snap.Result, &r) != nil || r.HighWater != 1 {
		t.Fatal("wrong high water")
	}
	p.call("bridge.confirm", `{"subscriptionId":"`+r.SubscriptionID+`","highWater":0}`, "", "RESET_REQUIRED")
	for range 17 {
		p.EmitEvent("ability.changed", nil)
	}
	p.call("bridge.confirm", `{"subscriptionId":"`+r.SubscriptionID+`","highWater":1}`, "", "RESET_REQUIRED")
	for range 64 {
		p.PrepareMessage(context.Background(), localPage, p.frame("ability.list", "{}", ""), true)
	}
	p.call("ability.list", "{}", "", "QUEUE_FULL")
	for range 4 {
		p.PrepareMessage(t.Context(), localPage, p.frame("screen.stopSession", "{}", ""), true)
	}
	p.call("screen.stopSession", "{}", "", "QUEUE_FULL")
	page := bridgePage{}
	if !page.admit(256<<10, false) || page.admit(1, false) || !page.admit(1, true) {
		t.Fatal("byte limit")
	}
}

func TestBridgeRecoveryUnfinishedAndRetention(t *testing.T) {
	dir := t.TempDir()
	p := testPage(t, dir)
	b := p.broker
	for _, state := range []string{"executing", "reserved", "committed", "cancelled"} {
		op := "memory.delete"
		key := digest(b.profile, b.backend, b.account, "main", op, state)
		b.receipts[key] = actionReceipt{State: state, Fingerprint: digest("x"), Until: p.now.Add(retention(op)).UnixMilli(), Result: json.RawMessage(`{}`)}
		if err := b.saveLocked(t.Context(), policyChange{key: key, after: b.receipts[key]}); err != nil {
			t.Fatal(err)
		}
	}
	q := testPage(t, dir)
	q.now = p.now.Add(7*24*time.Hour - time.Millisecond)
	b = q.broker
	if !b.lookupReceipt(b.session, "main", "memory.delete", "committed", nil).OK || b.lookupReceipt(b.session, "pet", "memory.delete", "committed", nil).OK {
		t.Fatal("receipt scope or retention")
	}
	q.now = q.now.Add(time.Millisecond)
	if b.lookupReceipt(b.session, "main", "memory.delete", "committed", nil).OK {
		t.Fatal("expired receipt")
	}
	for _, state := range []string{"executing", "reserved"} {
		if b.receipts[digest(b.profile, b.backend, b.account, "main", "memory.delete", state)].State != "unknown" {
			t.Fatal("recovered pending state")
		}
		if b.lookupReceipt(b.session, "main", "memory.delete", state, nil).Error.Code != "RESULT_UNKNOWN" {
			t.Fatal("ambiguous receipt")
		}
	}
}
func TestBridgeGrantChangeAfterConfirmation(t *testing.T) {
	p := testPage(t, t.TempDir())
	p.handshake()
	p.approveNotify("old", "Amadeus", "private")
	token := p.broker.requests["old"].outcome.ContinuationID
	p.call("notify", `{"body":"private"}`, token, "INVALID_ID")
	run := p.PrepareMessage(t.Context(), localPage, p.frame("notify", `{"body":"private"}`, "old"), true)
	p.directoryFor("bob")
	p.handshake()
	if _, ok := run(); ok {
		t.Fatal("stale reply")
	}
	p.call("notify", `{"body":"private"}`, "old", "denied")
	p.approveNotify("changed", "Amadeus", "private")
	p.call("notify", `{"body":"different"}`, "changed", "denied")
	p.approveNotify("late", "Amadeus", "private")
	p.now = p.now.Add(approvalLifetime - time.Second)
	run = p.PrepareMessage(t.Context(), localPage, p.frame("notify", `{"body":"private"}`, "late"), true)
	p.now = p.now.Add(time.Second)
	if raw, _ := run(); !strings.Contains(string(raw), "EXPIRED") {
		t.Fatal(string(raw))
	}
	if p.host.calls.Load() != 0 {
		t.Fatal("expired or wrong subject reached provider")
	}
}
func TestBridgeConcurrentBusinessID(t *testing.T) {
	p := testPage(t, t.TempDir())
	p.handshake()
	runs := make([]func() ([]byte, bool), 16)
	for i := range runs {
		runs[i] = p.PrepareMessage(t.Context(), localPage, p.frame("openUrl", `{"url":"https://example.test"}`, "once"), true)
	}
	done := make(chan bool, len(runs))
	for _, run := range runs {
		go func() {
			raw, ok := run()
			done <- ok && (strings.Contains(string(raw), "handedOff") || strings.Contains(string(raw), "RESULT_UNKNOWN"))
		}()
	}
	for range runs {
		if !<-done {
			t.Fatal("unexpected duplicate result")
		}
	}
	if p.host.calls.Load() != 1 {
		t.Fatal(p.host.calls.Load())
	}
}

func TestBridgeWindowsAndBackendIsolation(t *testing.T) {
	dir := t.TempDir()
	p := testPage(t, dir)
	p.handshake()
	p.call("openUrl", `{"url":"https://example.test"}`, "link", "")
	work := p.PrepareMessage(t.Context(), localPage, p.frame("openUrl", `{"url":"https://example.test"}`, "queued"), true)
	ctx := p.PageContext()
	p.send = func([]byte) {}
	p.EmitEvent("backend.changed", nil)
	if ctx.Err() == nil {
		t.Fatal("live page after backend change")
	}
	if _, ok := work(); ok {
		t.Fatal("delivered stale work")
	}
	if err := p.broker.BeginBackendSession("person", dir, "cloud", "second"); err != nil {
		t.Fatal(err)
	}
	p.directoryFor("alice")
	p.handshake()
	p.call("bridge.receipt", `{"op":"openUrl","requestId":"link"}`, "", "RESULT_UNKNOWN")
	other := NewBridge(BridgeOptions{Role: "main", RuntimeID: p.v2.runtime, Ticket: "local", Broker: p.broker, Host: p.host})
	if other.v2.window == p.v2.window || other.v2.runtime != p.v2.runtime || other.v2.page.epoch == p.epoch {
		t.Fatal("window identity")
	}
	other.HandleMessage(localPage, `{"id":"c","op":"system.capabilities","ticket":"local","account":"alice"}`)
	raw := p.frame("openUrl", `{"url":"https://example.test"}`, "cross")
	if _, ok := other.HandleMessage(localPage, raw); ok {
		t.Fatal("cross-window dispatch")
	}
	pet := NewBridge(BridgeOptions{Role: "pet", Ticket: "local", Broker: p.broker, Host: p.host})
	if reply, _ := pet.HandleMessage(localPage, `{"id":"c","op":"system.capabilities","ticket":"local","account":"alice"}`); strings.Contains(string(reply), "v2Ops") {
		t.Fatal("pet advertised v2")
	}
	if _, ok := pet.HandleMessage(localPage, raw); ok {
		t.Fatal("wrong role")
	}
	if p.host.calls.Load() != 1 {
		t.Fatal("crossed isolation boundary")
	}
}

func TestBridgeWriterGrantRequiresLiveGesture(t *testing.T) {
	p := testPage(t, t.TempDir())
	p.handshake()
	var granted context.Context
	p.v2.takeover = func(page context.Context, sid string, rev int64) (string, bool) {
		granted = page
		return "lease", sid == "s" && rev == 7
	}
	const args = `{"sessionId":"s","revision":7}`
	invalid := strings.Replace(p.frame("bridge.writer", args, ""), "gesture", "untrusted", 1)
	if reply, _ := p.HandleMessage(localPage, invalid); granted != nil || !strings.Contains(string(reply), "DENIED") {
		t.Fatal("gesture bypass")
	}
	p.call("bridge.writer", args, "", "")
	if granted == nil || granted.Err() != nil {
		t.Fatal("missing page context")
	}
	p.ResetReady()
	if granted.Err() == nil {
		t.Fatal("old ticket still live")
	}
}

func (h *countedHost) CanInstallPackages() (bool, error)  { return true, nil }
func (h *countedHost) OpenInstallSettings() (bool, error) { return true, nil }
func (h *countedHost) DownloadAndInstallAPK(_ context.Context, _ string, _ func(AppUpdateProgress)) error {
	h.calls.Add(1)
	return nil
}

func TestUpdaterReceiptHandoffAndReplay(t *testing.T) {
	dir := t.TempDir()
	p := testPage(t, dir)
	p.handshake()
	args := `{"candidateId":"` + strings.Repeat("a", 64) + `"}`
	const op = "appUpdate.downloadAndInstall"
	a := p.call(op, args, "install-one", "")
	b := p.call(op, args, "install-one", "")
	if p.host.calls.Load() != 1 || !strings.Contains(string(a.Result), "handedOff") || string(a.Result) != string(b.Result) {
		t.Fatal("duplicate handoff")
	}
	p.call(op, strings.Replace(args, strings.Repeat("a", 64), strings.Repeat("b", 64), 1), "install-one", "CONFLICT")
	q := testPage(t, dir)
	q.handshake()
	q.call(op, args, "install-one", "")
	if q.host.calls.Load() != 0 {
		t.Fatal("replayed on restart")
	}
}
