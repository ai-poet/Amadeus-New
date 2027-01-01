package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/contracts"
)

func TestCompileAbilityCatalogRejectsInvalidDefinitions(t *testing.T) {
	for name, edit := range map[string]func(*abilityCatalog){
		"zero version":        func(c *abilityCatalog) { c.Version = 0 },
		"future version":      func(c *abilityCatalog) { c.Version = 2 },
		"item version":        func(c *abilityCatalog) { version := 2; c.Items[0].Version = &version },
		"duplicate name":      func(c *abilityCatalog) { c.Items = append(c.Items, c.Items[0]) },
		"duplicate operation": func(c *abilityCatalog) { c.Items[0].Operations[1] = "try" },
		"missing platform":    func(c *abilityCatalog) { c.Items[0].Platforms = nil },
		"unknown platform":    func(c *abilityCatalog) { c.Items[0].Platforms = []string{"watch"} },
		"missing executor":    func(c *abilityCatalog) { c.Items[0].Operations[1] = "chat.elevate" },
		"unknown bridge":      func(c *abilityCatalog) { c.Items[0].BridgeOps = []string{"admin"} },
		"unknown condition":   func(c *abilityCatalog) { c.Items[0].Alternatives = [][]string{{"unknown"}} },
		"unknown optional":    func(c *abilityCatalog) { c.Items[0].Optional = []string{"unknown"} },
		"cross platform":      func(c *abilityCatalog) { c.Items[0].Alternatives = [][]string{{"camera", "usage"}} },
		"incomplete branches": func(c *abilityCatalog) { c.Items[0].BranchPlatforms = [][]string{{"android"}} },
		"manual bypass":       func(c *abilityCatalog) { c.Items[0].ManualOnly = true },
	} {
		t.Run(name, func(t *testing.T) {
			var c abilityCatalog
			if err := json.Unmarshal(contracts.Abilities, &c); err != nil {
				t.Fatal(err)
			}
			edit(&c)
			if _, err := compileCatalog(c); err == nil {
				t.Fatal("invalid catalog accepted")
			}
		})
	}
}
func TestB1Manifest(t *testing.T) {
	if len(catalog.Keys) != 18 || len(registered) != 128 {
		t.Fatal(len(catalog.Keys), len(registered))
	}
	for _, op := range strings.Fields("screen.lookOnce screen.lookAck screen.stopSession videoWatch.status videoWatch.lease apps.launch dialer.open draft.compose alarm.capabilities alarm.sync call.consumePending context.busy window.focus research.open file.pickFiles files.plan reminder.createLocal profile.transfer stage.syncState") {
		if !slices.ContainsFunc(catalog.Items, func(d definition) bool { return slices.Contains(d.Operations, op) }) {
			t.Fatal(op)
		}
	}
	for _, d := range catalog.Items {
		if (d.ManualOnly || d.Risk == "high" || d.ID == "call.incoming" || d.ID == "video.watch") && d.AgentPolicy == "on" {
			t.Fatal(d.ID)
		}
	}
	b := NewPermissionBroker("android", &fakePermissionAdapter{state: "granted"}, nil, nil)
	for _, id := range []string{"device.control", "notification.read", "profile.transfer", "context.busy", "draft.compose", "research.open"} {
		a := b.List(t.Context(), 0, id).Items[0]
		if a.Supported || a.Available || a.Policy != "off" || len(a.EffectiveOps) != 0 || a.Fallback == "" || b.Discoverable(id) {
			t.Fatal(a)
		}
	}
	for _, k := range []string{"notification.listen", "accessibility", "shizuku"} {
		g, err := b.ProbeMany(t.Context(), []string{k})
		if err != nil || g.Items[0].State != "unavailable" {
			t.Fatal(g, err)
		}
	}
	keys := make([]string, 32)
	for i := range keys {
		keys[i] = "mic"
	}
	if g, err := b.ProbeMany(t.Context(), keys); err != nil || len(g.Items) != 32 {
		t.Fatal(g, err)
	}
}
func TestWholeBranchAndEffectiveSnapshot(t *testing.T) {
	for _, tc := range []struct {
		platform, id string
		want         []string
	}{
		{"linux", "pet.overlay", []string{}}, {"android", "pet.overlay", []string{"overlay"}},
		{"windows", "screen.look", []string{"screenRecording"}}, {"android", "screen.look", []string{"usage", "screenRecording"}},
		{"ios", "notify.send", []string{"notification.post"}}, {"android", "notify.send", []string{"notification.post", "notification.channel"}},
	} {
		b := NewPermissionBroker(tc.platform, &fakePermissionAdapter{state: "prompt"}, nil, nil)
		a := b.List(t.Context(), 0, tc.id).Items[0]
		if a.Available != (len(tc.want) == 0) || a.Policy != a.AgentPolicy || !slices.EqualFunc(a.Needs, tc.want, func(n Need, k string) bool { return n.Key == k }) {
			t.Fatal(a)
		}
		raw, _ := json.Marshal(a)
		var wire map[string]any
		if json.Unmarshal(raw, &wire) != nil || wire["needs"] == nil || wire["available"] == nil || wire["policy"] == nil || wire["effectiveOps"] == nil {
			t.Fatal(string(raw))
		}
	}
	granted := func(k string) Need { return Need{GrantState: GrantFor(k, "granted")} }
	denied := func(k string) Need { return Need{GrantState: GrantFor(k, "denied")} }
	s, m, k := bestBranch([][]Need{{granted("mic"), denied("camera")}, {denied("mic"), granted("camera")}})
	if s == "ready" || len(m) != 1 || len(k) != 2 {
		t.Fatal(s, m, k)
	}
}
func TestAdvertisementRoleAndProviderIntersection(t *testing.T) {
	enabled := true
	b := NewPermissionBroker("android", &fakePermissionAdapter{state: "granted"}, func(id string) bool { return enabled }, nil)
	backend := &fakeBackend{}
	backend.caps.Capabilities.Bridge = BridgeCap{Version: 1, Ops: SupportedBridgeOps()}
	bridge := NewBridge(BridgeOptions{Broker: b, Host: backend, UIProof: "proof"})
	ctx := func() context.Context { return bridge.abilityContext(Request{}) }
	a := b.List(ctx(), 0, "clipboard").Items[0]
	if !a.Available {
		t.Fatal(a)
	}
	in := Invocation{"r", "clipboard", "self.phone.read_clipboard", nil}
	out, _ := b.Prepare(ctx(), in)
	if out.Reason != "confirm" {
		t.Fatal(out)
	}
	backend.caps.Capabilities.Bridge.Ops = slices.DeleteFunc(SupportedBridgeOps(), func(op string) bool { return op == "clipboard.read" })
	a = b.List(ctx(), a.Revision, "clipboard").Items[0]
	if slices.Contains(a.EffectiveOps, in.Operation) || !slices.Contains(a.EffectiveOps, "self.phone.write_clipboard") || a.Reason != "missing_operation" {
		t.Fatal(a)
	}
	if o, _ := b.Resume(ctx(), out.ContinuationID); o.State != "unsupported" {
		t.Fatal(o)
	}
	if o, _ := b.Prepare(ctx(), in); o.State != "unsupported" {
		t.Fatal(o)
	}
	backend.caps.Capabilities.Bridge.Ops = nil
	if a = b.List(ctx(), 0, "clipboard").Items[0]; a.Supported || a.Available || a.Reason != "missing_operation" {
		t.Fatal(a)
	}
	backend.caps.Capabilities.Bridge.Ops = SupportedBridgeOps()
	enabled = false
	if a = b.List(ctx(), 0, "clipboard").Items[0]; a.Supported || a.Reason != "provider_unavailable" {
		t.Fatal(a)
	}
	enabled = true
	remote := bridge.abilityContext(Request{remote: true})
	if a = b.List(remote, 0, "clipboard").Items[0]; a.Supported || a.Reason != "role_denied" {
		t.Fatal(a)
	}
	if bridge.dispatchAbility(Request{remote: true, Op: "ability.prepare"}).OK {
		t.Fatal("remote role")
	}
	if bridge.dispatchAbility(Request{Op: "ability.prepare", Args: json.RawMessage(`{"version":2,"requestId":"x","ability":"chat","operation":"try"}`)}).OK {
		t.Fatal("bad version")
	}
}
func TestConsentScopeReplayAndDeny(t *testing.T) {
	ctx := t.Context()
	b := NewPermissionBroker("android", nil, nil, nil)
	v := Invocation{"a", "volume", "self.audio_speaker.set_volume", json.RawMessage(`{"volume":30}`)}
	o, _ := b.Prepare(ctx, v)
	if o.Reason != "confirm" {
		t.Fatal(o)
	}
	for _, id := range []string{"unknown", ""} {
		if _, err := b.Resolve(ctx, Resolution{id, "", "confirm"}, true); err == nil || err.Error() != "unknown request" {
			t.Fatal(err)
		}
	}
	if _, err := b.Resolve(ctx, Resolution{"a", "", "confirm_session"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Resolve(ctx, Resolution{"a", "", "confirm"}, true); err == nil {
		t.Fatal("duplicate confirm")
	}
	changed := v
	changed.Args = json.RawMessage(`{"volume":31}`)
	if err := b.ConsumeApproved(ctx, o.ContinuationID, changed); err == nil {
		t.Fatal("changed target")
	}
	var count atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if b.ConsumeApproved(ctx, o.ContinuationID, v) == nil {
				count.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
	if _, err := b.Prepare(ctx, v); !errors.Is(err, ErrConsumed) {
		t.Fatal(err)
	}
	v.RequestID = "b"
	if next, _ := b.Prepare(ctx, v); next.State != "ready" {
		t.Fatal(next)
	}
	changed.RequestID = "c"
	if next, _ := b.Prepare(ctx, changed); next.Reason != "confirm" {
		t.Fatal(next)
	}
	if err := b.BeginSession("another", ""); err != nil {
		t.Fatal(err)
	}
	v.RequestID = "d"
	if next, _ := b.Prepare(ctx, v); next.Reason != "confirm" {
		t.Fatal(next)
	}
	_, _ = b.Resolve(ctx, Resolution{"d", "", "decline_session"}, true)
	v.RequestID = "e"
	if next, _ := b.Prepare(ctx, v); next.State != "denied" {
		t.Fatal(next)
	}
	for _, id := range []string{"one", "two"} {
		mail := Invocation{id, "email", "self.email.send", json.RawMessage(`{"to":"private"}`)}
		out, _ := b.Prepare(ctx, mail)
		if out.Reason != "confirm" {
			t.Fatal(out)
		}
		if _, err := b.Resolve(ctx, Resolution{id, "", "confirm_session"}, true); err == nil {
			t.Fatal("remembered external")
		}
		if _, err := b.Resolve(ctx, Resolution{id, "", "confirm"}, true); err != nil {
			t.Fatal(err)
		}
		if err := b.ConsumeApproved(ctx, out.ContinuationID, mail); err != nil {
			t.Fatal(err)
		}
	}
}
func TestProviderRechecksTargetPolicyAndAudit(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	b := NewPermissionBroker("android", nil, nil, nil)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	if err := b.BeginSession("private-profile", dir); err != nil {
		t.Fatal(err)
	}
	h := &fakeBackend{}
	h.caps.Capabilities.Bridge = BridgeCap{Version: 1, Ops: SupportedBridgeOps()}
	bridge := NewBridge(BridgeOptions{Broker: b, Host: h})
	in := Invocation{"private-id", "app.open", "self.app.open", json.RawMessage(`{"target":"maps"}`)}
	run := func(url string) bool {
		args, _ := json.Marshal(map[string]string{"url": url, "requestId": in.RequestID})
		return bridge.dispatch(Request{ID: "message", Op: "openUrl", Args: args}).OK
	}
	const maps = "https://www.google.com/maps/"
	_, _ = b.Prepare(ctx, in)
	if run(maps) {
		t.Fatal("missing consent")
	}
	_, _ = b.Resolve(ctx, Resolution{in.RequestID, "", "confirm"}, true)
	if run(maps+"?q=private") || run("https://maps.apple.com/") || !run(maps) || run(maps) {
		t.Fatal("target binding or replay")
	}
	in.RequestID = "again"
	_, _ = b.Prepare(ctx, in)
	_, _ = b.Resolve(ctx, Resolution{in.RequestID, "", "confirm"}, true)
	a, err := b.SetPolicy(ctx, PolicyUpdate{"app.open", "off", 0}, true)
	if err != nil || a.Available || len(a.EffectiveOps) > 0 || run(maps) {
		t.Fatal(a, err)
	}
	path := filepath.Join(dir, "ability-audit-2027-01-01.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "maps") {
		t.Fatal(err, string(raw))
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatal(lines)
	}
	for _, line := range lines {
		var fields map[string]string
		if json.Unmarshal([]byte(line), &fields) != nil || len(fields) != 4 || len(fields["id"]) != 8 || fields["duration"] != "under_1s" || fields["op"] != "app.open/self.app.open" || !slices.Contains([]string{"handed_off", "cancelled"}, fields["result"]) {
			t.Fatal(line)
		}
	}
	now = now.Add(14 * 24 * time.Hour)
	if err = b.BeginSession("p", dir); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("retention", err)
	}
}

type leaseFixture struct {
	fakeBackend
	leases []int
}

func (h *leaseFixture) VideoWatchLease(minutes int) (VideoWatchStatusResult, error) {
	h.leases = append(h.leases, minutes)
	return VideoWatchStatusResult{Supported: true, Running: minutes > 0}, nil
}
func TestAbilityWireAndStopAfterRevocation(t *testing.T) {
	h := &leaseFixture{}
	h.caps.Capabilities.Bridge = BridgeCap{Version: 1, Ops: SupportedBridgeOps()}
	f := &fakePermissionAdapter{state: "granted"}
	b := NewPermissionBroker("android", f, nil, nil)
	bridge := NewBridge(BridgeOptions{Host: h, Broker: b, UIProof: "proof"})
	call := func(op, args string) Response {
		raw, ok := bridge.HandleMessage("http://localhost:3000", `{"id":"r","uiProof":"proof","op":"`+op+`","args":`+args+`}`)
		var reply Response
		if !ok || json.Unmarshal(raw, &reply) != nil {
			t.Fatal(string(raw))
		}
		return reply
	}
	const prepare = `{"requestId":"clip","ability":"clipboard","operation":"self.phone.write_clipboard","args":{"text":"a&b"}}`
	if !call("ability.prepare", prepare).OK || call("ability.prepare", prepare).OK {
		t.Fatal("duplicate prepare")
	}
	if !call("ability.resolve", `{"requestId":"clip","key":"","action":"confirm"}`).OK {
		t.Fatal("confirm")
	}
	if call("clipboard.write", `{"requestId":"clip","text":"changed"}`).OK || h.clipboard != "" {
		t.Fatal("target changed")
	}
	const write = `{"requestId":"clip","text":"a&b"}`
	if !call("clipboard.write", write).OK || h.clipboard != "a&b" || call("clipboard.write", write).OK {
		t.Fatal("clipboard permit")
	}
	if !call("ability.prepare", `{"requestId":"dial","ability":"dial","operation":"self.phone.dial","args":{"number":"1234"}}`).OK ||
		!call("ability.resolve", `{"requestId":"dial","action":"confirm","key":""}`).OK {
		t.Fatal("dial approval")
	}
	if call("openUrl", `{"url":"tel:4321","requestId":"dial"}`).OK || !call("openUrl", `{"url":"tel:1234","requestId":"dial"}`).OK {
		t.Fatal("dial target")
	}
	const start = `{"minutes":10}`
	h.caps.Capabilities.Fun = &FunCap{VideoWatch: &VideoWatchCap{Supported: true}}
	if a := b.List(bridge.abilityContext(Request{}), 0, "video.watch").Items[0]; !a.Supported || a.Available || a.Reason != "feature_disabled" || call("videoWatch.lease", start).OK {
		t.Fatal(a)
	}
	h.caps.Capabilities.Fun.VideoWatch.Enabled = true
	if !call("videoWatch.lease", start).OK || call("videoWatch.lease", start).OK {
		t.Fatal("lease replay")
	}
	f.state = "denied"
	h.caps.Capabilities.Bridge.Ops = nil
	if !call("videoWatch.lease", `{"minutes":0}`).OK || !slices.Equal(h.leases, []int{10, 0}) {
		t.Fatal(h.leases)
	}
	for _, op := range []string{"ability.resume", "ability.cancel", "ability.resolve"} {
		if call(op, `{"continuationId":"fake","requestId":"fake","action":"confirm"}`).OK {
			t.Fatal(op)
		}
	}
}

type conflictingProbe struct{ fakePermissionAdapter }

func (*conflictingProbe) Probe(context.Context, []string) ([]GrantState, error) {
	return []GrantState{GrantFor("mic", "denied"), GrantFor("mic", "granted")}, nil
}
func TestConflictingProbeCannotUndoDenial(t *testing.T) {
	b := NewPermissionBroker("android", &conflictingProbe{}, nil, nil)
	a := b.List(t.Context(), 0, "realtime.voice").Items[0]
	if a.Available || len(a.Needs) != 1 || a.Needs[0].State != "denied" {
		t.Fatal(a)
	}
}
