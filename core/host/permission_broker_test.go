package host

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

type fakePermissionAdapter struct {
	state  string
	calls  atomic.Int32
	probes atomic.Int32
}

func (f *fakePermissionAdapter) Probe(_ context.Context, keys []string) ([]GrantState, error) {
	f.probes.Add(1)
	var results []GrantState
	for _, k := range keys {
		results = append(results, GrantFor(k, f.state))
	}
	return results, nil
}
func (f *fakePermissionAdapter) Request(_ context.Context, key, id string) (GrantState, error) {
	f.calls.Add(1)
	return GrantFor(key, f.state), nil
}
func (f *fakePermissionAdapter) OpenSettings(context.Context, string) (bool, error) {
	f.calls.Add(1)
	return true, nil
}
func (f *fakePermissionAdapter) Changes() <-chan GrantState { return nil }

func TestAbilityContractMatrix(t *testing.T) {
	ctx := t.Context()
	for _, platform := range []string{"android", "ios", "macos", "windows", "linux", "web"} {
		for _, state := range []string{"granted", "denied", "prompt", "unknown", "limited", "unavailable"} {
			f := &fakePermissionAdapter{state: state}
			b := NewPermissionBroker(platform, f, nil, nil)
			l := b.List(ctx, 0, "")
			if len(l.Items) != 39 || len(b.List(ctx, l.Revision, "").Items) != 0 {
				t.Fatalf("bad snapshot on %s", platform)
			}
			for _, a := range l.Items {
				supported := slices.Contains(a.Platforms, platform) && !manualAbility(a.ID)
				if a.ID == "" || a.Example == "" || a.Purpose == "" || a.Destination == "" || a.Fallback == "" || len(a.Alternatives) == 0 {
					t.Fatal(a)
				}
				want := "ready"
				if !supported {
					want = "unavailable"
				} else if len(a.Alternatives[0]) != 0 {
					want = GrantFor("", state).SystemStatus
				}
				if a.SystemStatus != want || a.Supported != (want != "unavailable") {
					t.Fatalf("%s:%s %s %s want %s", platform, state, a.ID, a.SystemStatus, want)
				}
				for _, op := range a.Operations {
					id := a.ID + "/" + op
					o, err := b.Prepare(ctx, Invocation{id, a.ID, op, nil})
					if err != nil {
						t.Fatal(err)
					}
					switch {
					case !a.Supported:
						if o.State != "unsupported" {
							t.Fatal(o)
						}
					case !slices.Contains(a.EffectiveOps, op):
						if o.State != "unsupported" || o.Reason != "missing_operation" {
							t.Fatal(o)
						}
					case want != "ready":
						if o.State != "pending_user" || len(o.Missing) == 0 {
							t.Fatal(o)
						}
					case mustConfirm(a, op):
						if o.Reason != "confirm" {
							t.Fatal(o)
						}
					default:
						if o.State != "ready" {
							t.Fatal(o)
						}
					}
				}
			}
			if f.calls.Load() != 0 {
				t.Fatal("discovery or prepare touched system UI")
			}
		}
	}
}
func TestAlternativesAndOptional(t *testing.T) {
	for _, row := range []struct {
		branches [][]Need
		want     string
	}{
		{[][]Need{{{GrantState: GrantFor("mic", "unavailable")}}, {}}, "ready"},
		{[][]Need{{{GrantState: GrantFor("mic", "unknown")}}, {{GrantState: GrantFor("camera", "prompt")}}}, "action"},
		{[][]Need{{{GrantState: GrantFor("mic", "denied")}, {GrantState: GrantFor("camera", "unknown")}}}, "degraded"},
	} {
		got, _ := best(row.branches)
		if got != row.want {
			t.Fatal(got)
		}
	}
}
func TestPermissionBrokerLifecycle(t *testing.T) {
	ctx := t.Context()
	f := &fakePermissionAdapter{state: "prompt"}
	b := NewPermissionBroker("android", f, nil, nil)
	now := time.Now()
	b.now = func() time.Time { return now }
	in := Invocation{"a", "vision.camera", "try", json.RawMessage(`{"scope":1}`)}
	o, err := b.Prepare(ctx, in)
	if err != nil || o.State != "pending_user" || !slices.Equal(o.Missing, []string{"camera"}) {
		t.Fatal(o, err)
	}
	r := Resolution{"a", "camera", "request"}
	if _, err = b.Resolve(ctx, r, false); err == nil {
		t.Fatal("model requested UI")
	}
	if _, err = b.Resolve(ctx, Resolution{"a", "mic", "request"}, true); err == nil {
		t.Fatal("wrong scope")
	}
	for range 2 {
		got, err := b.Resolve(ctx, r, true)
		if err != nil || got.State != "pending_settings" {
			t.Fatal(got, err)
		}
	}
	if f.calls.Load() != 1 {
		t.Fatal("repeated OS request")
	}
	f.state = "granted"
	next, _ := b.Resume(ctx, o.ContinuationID)
	if next.Reason != "confirm" {
		t.Fatal("OS grant must not bypass risk", next)
	}
	ready, _ := b.Resolve(ctx, Resolution{"a", "", "confirm"}, true)
	again, _ := b.Resume(ctx, o.ContinuationID)
	if ready.State != "ready" || !reflect.DeepEqual(ready, again) {
		t.Fatal(ready, again)
	}
	in.Args = json.RawMessage(`{"scope":2}`)
	if _, err = b.Prepare(ctx, in); err == nil {
		t.Fatal("request ID must bind arguments")
	}
	f.state = "denied"
	revoked, _ := b.Resume(ctx, o.ContinuationID)
	if revoked.State != "cancelled" || revoked.Reason != "revoked" {
		t.Fatal(revoked)
	}
	for range 2 {
		if err = b.Cancel(ctx, o.ContinuationID); err != nil {
			t.Fatal(err)
		}
	}
	in.RequestID = "b"
	timed, _ := b.Prepare(ctx, in)
	now = now.Add(121 * time.Second)
	f.state = "granted"
	got, _ := b.Resume(ctx, timed.ContinuationID)
	if got.State != "failed" || got.Reason != "timeout" {
		t.Fatal(got)
	}
}
func TestPolicyBoundaryAndSession(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	b := NewPermissionBroker("android", nil, nil, nil)
	if err := b.BeginSession("one", dir); err != nil {
		t.Fatal(err)
	}
	u := PolicyUpdate{"clipboard", "off", 0}
	if _, err := b.SetPolicy(ctx, u, false); err == nil {
		t.Fatal("model wrote policy")
	}
	in := Invocation{"x", "clipboard", "self.phone.read_clipboard", nil}
	first, _ := b.Prepare(ctx, in)
	_, _ = b.Resolve(ctx, Resolution{"x", "", "decline_session"}, true)
	in.RequestID = "y"
	denied, _ := b.Prepare(ctx, in)
	if denied.Reason != "denied_by_session_cache" {
		t.Fatal(denied)
	}
	in.RequestID = "z"
	in.Operation = "self.phone.write_clipboard"
	other, _ := b.Prepare(ctx, in)
	if other.Reason != "confirm" {
		t.Fatal(other)
	}
	a, err := b.SetPolicy(ctx, u, true)
	if err != nil || a.State != "paused" || a.PolicyRevision != 1 {
		t.Fatal(a, err)
	}
	if _, err = b.SetPolicy(ctx, u, true); err == nil {
		t.Fatal("stale policy revision")
	}
	cancelled, _ := b.Resume(ctx, other.ContinuationID)
	if cancelled.State != "cancelled" {
		t.Fatal(cancelled)
	}
	if err = b.BeginSession("two", dir); err != nil || !b.Discoverable("clipboard") {
		t.Fatal("cross-profile policy")
	}
	if _, err = b.Resume(ctx, first.ContinuationID); err == nil {
		t.Fatal("cross-profile resume")
	}
	if err = b.BeginSession("one", dir); err != nil || b.Discoverable("clipboard") {
		t.Fatal("pause lost")
	}
}

type summaryFixture struct{ calls int }

func (s *summaryFixture) ReadSummary(fields []string) map[string]any {
	s.calls++
	return map[string]any{"batteryPct": 101, "charging": false, "freeBytes": "9999999999999999", "uuid": "redacted", "model": "redacted"}
}
func TestDeviceSummaryProjection(t *testing.T) {
	f := &fakePermissionAdapter{}
	b := NewPermissionBroker("android", f, nil, nil)
	reader := &summaryFixture{}
	for _, fields := range [][]string{nil, {"platform", "platform"}, {"model"}, {"uuid"}, {"platform", "batteryPct", "charging", "freeBytes", "osMajor", "extra"}} {
		r := b.Summary(t.Context(), DeviceQuery{fields, "r"}, reader)
		if r.OK || r.Data != nil || r.Error.Code != "INVALID_ARGUMENT" {
			t.Fatal(r)
		}
	}
	r := b.Summary(t.Context(), DeviceQuery{[]string{"platform", "batteryPct", "charging", "freeBytes", "osMajor"}, "ok"}, reader)
	if !r.OK || r.RequestID != "ok" || len(r.Data.Values) != 5 || r.Data.Values["freeBytes"] != "9999999999999999" || r.Data.Values["charging"] != false || !slices.Equal(r.Data.Missing, []string{"batteryPct", "osMajor"}) {
		t.Fatal(r.Data)
	}
	if reader.calls != 1 || f.probes.Load() != 0 || f.calls.Load() != 0 {
		t.Fatal("unnecessary sensitive reads")
	}
}
func TestAbilityBridgeProofAndProbeLimits(t *testing.T) {
	f := &fakePermissionAdapter{state: "granted"}
	b := NewPermissionBroker("android", f, nil, nil)
	for _, keys := range [][]string{nil, {"arbitrary.intent"}, make([]string, 33)} {
		if _, err := b.ProbeMany(t.Context(), keys); err == nil {
			t.Fatal("invalid probe")
		}
	}
	bridge := NewBridge(BridgeOptions{Host: &fakeBackend{caps: CapabilitiesSnapshot{Capabilities: CapabilitiesMap{Bridge: BridgeCap{Version: 1, Ops: SupportedBridgeOps()}}}}, Broker: b, UIProof: "ui", AllowedOrigins: []string{"https://remote.test", "http://127.0.0.1:8000"}})
	for _, tc := range []struct {
		origin, proof string
		want          bool
	}{{"https://remote.test", "ui", false}, {"http://127.0.0.1:8000", "", false}, {"http://127.0.0.1:8000", "ui", true}} {
		raw, ok := bridge.HandleMessage(tc.origin, `{"id":"1","op":"ability.setPolicy","uiProof":"`+tc.proof+`","args":{"id":"location","ifPolicyRevision":0,"agentPolicy":"off","trusted":true}}`)
		var response Response
		if !ok || json.Unmarshal(raw, &response) != nil || response.OK != tc.want {
			t.Fatalf("%s", raw)
		}
	}
}

func TestBrokenPolicyDoesNotReenableActions(t *testing.T) {
	b := NewPermissionBroker("android", nil, nil, nil)
	dir := t.TempDir()
	if err := b.BeginSession("p", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.path, []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	if b.BeginSession("p", dir) == nil || b.Discoverable("clipboard") {
		t.Fatal("silently lost user policy")
	}
	if _, err := b.SetPolicy(t.Context(), PolicyUpdate{"clipboard", "on", 0}, true); err == nil {
		t.Fatal("overwrote damaged settings")
	}
}

type queuedAdapter struct {
	fakePermissionAdapter
	entered chan struct{}
}

func (a *queuedAdapter) Request(ctx context.Context, k, id string) (GrantState, error) {
	close(a.entered)
	<-ctx.Done()
	return GrantFor(k, "granted"), nil
}

func TestCancelDetachesQueuedRequest(t *testing.T) {
	a := &queuedAdapter{fakePermissionAdapter: fakePermissionAdapter{state: "prompt"}, entered: make(chan struct{})}
	b := NewPermissionBroker("android", a, nil, nil)
	o, err := b.Prepare(t.Context(), Invocation{"once", "vision.camera", "try", nil})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan Outcome, 1)
	go func() {
		result, _ := b.Resolve(t.Context(), Resolution{"once", "camera", "request"}, true)
		done <- result
	}()
	select {
	case <-a.entered:
	case <-time.After(time.Second):
		t.Fatal("no turn")
	}
	if err := b.Cancel(t.Context(), o.ContinuationID); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.State != "cancelled" {
			t.Fatal(result)
		}
	case <-time.After(time.Second):
		t.Fatal("permission adapter not cancelled")
	}
}
