package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func activePrefs() host.ContactPrefs {
	return host.ContactPrefs{Enabled: true, Mode: "normal", Quiet: "22:00-08:00", Start: 480, End: 1320, Calls: true, Greeting: true, Bubbles: true}
}
func testLedger(t *testing.T, now *time.Time) *contactLedger {
	t.Helper()
	l := &contactLedger{path: filepath.Join(t.TempDir(), "book.json"), now: func() time.Time { return *now }}
	if err := l.configure("session", "private-account", activePrefs(), false); err != nil {
		t.Fatal(err)
	}
	return l
}
func expectContact(t *testing.T, l *contactLedger, k, id, s string, want bool) contactRecord {
	t.Helper()
	r, ok := l.reserve(k, id, s)
	if ok != want {
		t.Fatalf("%s %s at %v got %v, want %v", k, id, l.now(), ok, want)
	}
	return r
}
func TestContactLedgerRollingBudget(t *testing.T) {
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	now := start
	l := testLedger(t, &now)
	r := expectContact(t, l, "call", "1", "lock", true)
	if !l.mark(r.ContactIDs, "posted") || !l.mark(r.ContactIDs, "unknown") {
		t.Fatal("unknown handoff")
	}
	now = start.Add(4*time.Hour - time.Second)
	expectContact(t, l, "bubble", "early", "card", false)
	now = start.Add(4 * time.Hour)
	p := activePrefs()
	p.Mode = "active"
	if err := l.configure("other", "other-profile", p, false); err != nil {
		t.Fatal(err)
	}
	expectContact(t, l, "greeting", "external", "notification", false)
	expectContact(t, l, "bubble", "2", "card", true)
	now = start.Add(8 * time.Hour)
	expectContact(t, l, "bubble", "3", "card", false)
	now = start.Add(23*time.Hour + 59*time.Minute)
	expectContact(t, l, "bubble", "midnight", "card", false)
	now = start.Add(day)
	expectContact(t, l, "call", "4", "lock", true)
	now = start.Add(day * 6)
	expectContact(t, l, "call", "week", "card", false)
	now = start.Add(day * 7)
	expectContact(t, l, "call", "boundary", "card", true)
	now = start
	expectContact(t, l, "bubble", "rollback", "card", false)
	expectContact(t, l, "reminder", "explicit", "notification", true)
	data, _ := os.ReadFile(l.path)
	if strings.Contains(string(data), "private-account") || strings.Contains(string(data), "other-profile") {
		t.Fatal("identity persisted")
	}
}
func TestContactLedgerClockWindowsAndDST(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		h, m int
		kind string
		ok   bool
	}{
		{7, 59, "bubble", false}, {8, 0, "bubble", true}, {9, 59, "call", false}, {10, 0, "call", true}, {20, 59, "call", true}, {21, 0, "call", false}, {21, 59, "bubble", true}, {22, 0, "bubble", false}, {0, 0, "bubble", false},
	} {
		now := time.Date(2027, 3, 14, tc.h, tc.m, 0, 0, zone)
		l := testLedger(t, &now)
		expectContact(t, l, tc.kind, "one", "card", tc.ok)
	}
	for _, d := range []time.Time{time.Date(2027, 3, 13, 12, 0, 0, 0, zone), time.Date(2027, 11, 6, 12, 0, 0, 0, zone)} {
		now := d
		l := testLedger(t, &now)
		expectContact(t, l, "call", "first", "card", true)
		now = d.AddDate(0, 0, 1)
		expectContact(t, l, "call", "second", "card", now.Sub(d) >= day)
	}
	now := time.Date(2027, 3, 14, 12, 0, 0, 0, zone)
	l := testLedger(t, &now)
	p := activePrefs()
	p.Quiet = "21:00-13:00"
	l.configure("session", "private-account", p, false)
	expectContact(t, l, "bubble", "legacy", "card", false)
	p.Quiet = "22:00-08:00"
	p.Start = 780
	l.configure("session", "private-account", p, false)
	expectContact(t, l, "bubble", "selected", "card", false)
	p.Mode = "quiet"
	p.Start = 0
	l.configure("session", "private-account", p, false)
	expectContact(t, l, "bubble", "quiet", "card", false)
	expectContact(t, l, "reminder", "scheduled", "notification", true)
}
func TestContactLedgerLifecycleAndCooldown(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	l := testLedger(t, &now)
	r := expectContact(t, l, "call", "miss", "lock", true)
	l.mark(r.ContactIDs, "posted")
	now = now.Add(2 * day)
	expectContact(t, l, "call", "stillCooling", "lock", false)
	now = now.Add(time.Minute)
	r = expectContact(t, l, "call", "again", "lock", true)
	l.mark(r.ContactIDs, "posted")
	l.mark(r.ContactIDs, "shown")
	if !l.mark(r.ContactIDs, "declined") || l.mark(r.ContactIDs, "accepted") {
		t.Fatal("terminal response")
	}
	st, _ := l.status()
	if !st.Paused || st.Cooldown != now.Add(7*day).UnixMilli() {
		t.Fatal(st)
	}
	now = now.Add(8 * day)
	expectContact(t, l, "call", "blocked", "lock", false)
	l.configure("session", "private-account", activePrefs(), true)
	r = expectContact(t, l, "call", "resumed", "lock", true)
	forged := r.ContactIDs
	forged.ActionID = "other"
	if l.mark(forged, "posted") || l.mark(r.ContactIDs, "connected") {
		t.Fatal("wrong action or order")
	}
	for _, s := range []string{"posted", "shown", "accepted", "connected"} {
		if !l.mark(r.ContactIDs, s) {
			t.Fatal(s)
		}
	}
	var book contactBook
	raw, _ := os.ReadFile(l.path)
	if json.Unmarshal(raw, &book) != nil {
		t.Fatal("ledger")
	}
	x := book.Rows[len(book.Rows)-1]
	if x.Posted == 0 || x.Shown == 0 || x.Accepted == 0 || x.Connected == 0 {
		t.Fatal(x)
	}
}
func TestContactLedgerBusyAndRebuild(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	l := testLedger(t, &now)
	h := &ScopeHost{stageHub: newStageStateHub(nil)}
	l.busy = h.contactBusy
	for _, patch := range []func(*StageSnapshot){func(s *StageSnapshot) { s.Focus = true }, func(s *StageSnapshot) { s.InCall = true }, func(s *StageSnapshot) { s.Recording = true }} {
		h.stageHub.snap = StageSnapshot{}
		patch(&h.stageHub.snap)
		if !h.contactBusy() {
			t.Fatal("missing stage block")
		}
	}
	h.stageHub.snap = StageSnapshot{}
	end := h.authorizing()
	expectContact(t, l, "reminder", "dialog", "notification", false)
	end()
	expectContact(t, l, "reminder", "dialog", "notification", false)
	p := activePrefs()
	p.Meeting = true
	l.configure("session", "private-account", p, false)
	expectContact(t, l, "call", "meeting", "lock", false)
	p.Meeting = false
	l.configure("session", "private-account", p, false)
	expectContact(t, l, "call", "meeting", "lock", false)
	expectContact(t, l, "greeting", "invalid", "lock", false)
	r := expectContact(t, l, "greeting", "card", "card", true)
	l.mark(r.ContactIDs, "posted")
	l = &contactLedger{path: l.path, now: l.now}
	l.configure("new-session", "private-account", host.ContactPrefs{}, false)
	l.configure("new-session", "private-account", p, false)
	st, _ := l.status()
	if st.Unread == nil || *st.Unread != r.ContactIDs {
		t.Fatal(st)
	}
	l.configure("bob", "bob", p, false)
	st, _ = l.status()
	if st.Unread != nil || l.mark(r.ContactIDs, "accepted") {
		t.Fatal("other profile")
	}
	now = now.Add(day)
	l.configure("session", "private-account", p, false)
	st, _ = l.status()
	if st.Unread != nil {
		t.Fatal("expired unread")
	}
}

type countedHost struct {
	system.Host
	count atomic.Int32
}

func (h *countedHost) Notify(n system.Notification) error { h.count.Add(1); return nil }
func TestContactLedgerMultiWindowEffects(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	l := testLedger(t, &now)
	backend := &countedHost{}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := &contactLedger{path: l.path, now: l.now, owner: l.owner}
			h := &reminderBubbleHost{Host: backend, ledger: w}
			_ = h.Notify(system.Notification{ID: "a", Occurrence: "one", Body: "private text"})
		}()
	}
	wg.Wait()
	if backend.count.Load() != 1 {
		t.Fatal(backend.count.Load())
	}
	resetPetCallDeliverDedupe()
	t.Cleanup(resetPetCallDeliverDedupe)
	var scope *core.Scope
	var hub *StageStateHub
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		hub = newStageStateHub(cx)
		authorizeTestQuotes(t, hub)
		return core.Text{Content: "root"}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid, Lifecycle: core.LifecycleBackground}))
	native := &fakeProactiveCallHost{embedded: true, triggerOK: false}
	r := expectContact(t, l, "call", "one", "lock", true)
	for i := 0; i < 2; i++ {
		err := deliverPetCallWithHostAndFront(scope, hub, native, nil, petCallNotice{Title: "private title", Body: "private line", ledger: l, ticket: r}, func() bool { return false })
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(native.triggered) != 1 || len(app.Notifications) != 0 {
		t.Fatal("double delivery")
	}
	raw, _ := os.ReadFile(l.path)
	if strings.Contains(string(raw), "private") {
		t.Fatal("text in ledger")
	}
}
func TestContactLedgerRevokeTimers(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := newBubbleFakeClock(now)
	l := testLedger(t, &now)
	cfg := config.DefaultSystemCapabilities().Fun
	cfg.CallMe.Enabled = true
	calls := newPetCallScheduler(petCallOptions{Ledger: l, Config: func() config.CallMeConfig { return cfg.CallMe }, StatePath: l.path + ".calls", Now: clock.Now, After: clock.After})
	bubbles := newPetBubbleScheduler(petBubbleOptions{Ledger: l, Config: func() config.PetBubblesConfig { return cfg.PetBubbles }, StatePath: l.path + ".bubbles", Now: clock.Now, After: clock.After})
	l.reload = func() { calls.ReloadConfig(); bubbles.ReloadConfig() }
	calls.Start()
	bubbles.Start()
	defer calls.Close()
	defer bubbles.Close()
	for _, mode := range []string{"today", "pause", "all", "quiet"} {
		p := activePrefs()
		l.configure("session", "private-account", p, false)
		if calls.stopFn == nil || bubbles.stopFn == nil {
			t.Fatal("not armed")
		}
		switch mode {
		case "today":
			p.Until = now.Add(day).UnixMilli()
		case "pause":
			p.Calls = false
			p.Bubbles = false
		case "all":
			p.Enabled = false
		case "quiet":
			p.Mode = "quiet"
		}
		l.configure("session", "private-account", p, false)
		if calls.stopFn != nil || bubbles.stopFn != nil || calls.state.NextAt != "" || bubbles.state.NextAt != "" || calls.state.PendingText != "" {
			t.Fatal(mode)
		}
	}
}

func TestContactS5AndroidContract(t *testing.T) {
	for file, terms := range map[string][]string{
		"Appointments":         {"transition(c, r, \"posted\")", "commit()", "consumePending", "row.put(\"consumed\", true)", "profile(c) != r.optString", "cancelOne(c", "CallQuotes.cancel", "currentInterruptionFilter", "isCapturing()", "isSessionActive()", "requests?.inProgress", "late !in", "fullScreenIntent"},
		"AlarmReceiver":        {"Appointments.receive", "setBypassDnd(false)", "if (fullScreen) setFullScreenIntent", "Appointments.reboot", "putExtra(\"triggerAt\""},
		"IncomingCallActivity": {"Appointments.event(this, owned, \"shown\")", "owned.actionId", "\"chat\" else \"call\"", "\"declined\""},
		"AmadeusApp":           {"Appointments.consumePending", "Appointments.sync", "Appointments.setBusy", "localAppointments"},
		"MainActivity":         {"Appointments.openNotification", "EXTRA_INTENT_CONSUMED"},
		"CallQuotes":           {"Appointments.event", "appointment?.get(\"invitationId\")", "appointment?.get(\"actionId\")"},
	} {
		s := stripKotlinComments(readAndroidHostFile(t, "app/src/main/java/dev/amadeus/host/"+file+".kt"))
		for _, v := range terms {
			if !strings.Contains(s, v) {
				t.Errorf("%s missing %s", file, v)
			}
		}
	}
}

func TestContactLedgerFailClosedAndRevocation(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	l := testLedger(t, &now)
	r := expectContact(t, l, "call", "scheduled", "card", true)
	p := activePrefs()
	p.Enabled = false
	l.configure("session", "private-account", p, false)
	if l.mark(r.ContactIDs, "posted") {
		t.Fatal("revoked ticket posted")
	}
	l.configure("session", "private-account", activePrefs(), false)
	r = expectContact(t, l, "call", "new", "card", true)
	if !l.mark(r.ContactIDs, "posted") || l.mark(r.ContactIDs, "posted") {
		t.Fatal("reservation reuse")
	}
	if err := os.WriteFile(l.path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(8 * day)
	expectContact(t, l, "bubble", "corrupt", "card", false)
}
func TestContactLedgerCaptureAndProfile(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	h := newScopeHost(nil)
	hub := newStageStateHub(nil)
	h.SetStageHub(hub)
	h.contacts = testLedger(t, &now)
	h.contacts.busy = h.contactBusy
	h.SyncQuote(QuoteProjection{Profile: "alice", Subject: "a", Revision: 1, Kind: "bind", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	p := activePrefs()
	if _, err := h.Contact(host.ContactCommand{Subject: "b", Op: "policy", Prefs: &p}); err == nil {
		t.Fatal("stale policy")
	}
	if _, err := h.Contact(host.ContactCommand{Subject: "a", Op: "policy", Prefs: &p}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"mic", "camera"} {
		lease, err := h.media.Acquire(t.Context(), key, "web", "capture", time.Now().Add(time.Minute), nil)
		if err != nil {
			t.Fatal(err)
		}
		expectContact(t, h.contacts, "bubble", key, "overlay", false)
		h.media.Released(lease)
		expectContact(t, h.contacts, "bubble", key, "overlay", false)
	}
	cmd := host.ContactCommand{Subject: "a", Op: "invite", ContactIDs: host.ContactIDs{OccurrenceID: "idle"}}
	status, err := h.Contact(cmd)
	if err != nil || status.Unread == nil {
		t.Fatalf("missing invitation %+v %v", status, err)
	}
	h.SyncQuote(QuoteProjection{Profile: "bob", Subject: "b", Revision: 2, Kind: "bind", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	if _, err = h.Contact(cmd); err == nil {
		t.Fatal("old owner issued invitation")
	}
}

func TestContactLedgerRebindPreservesMissedAndRevokesStaleWindow(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	stale := testLedger(t, &now)
	r := expectContact(t, stale, "call", "first", "lock", true)
	if !stale.mark(r.ContactIDs, "posted") {
		t.Fatal("not posted")
	}
	next := &contactLedger{path: stale.path, now: stale.now}
	next.configure("after-rebuild", "private-account", host.ContactPrefs{}, false)
	next.configure("after-rebuild", "private-account", activePrefs(), false)
	now = now.Add(day)
	expectContact(t, next, "call", "missed", "card", false)
	now = now.Add(3 * day)
	expectContact(t, stale, "bubble", "stale", "overlay", false)
	expectContact(t, next, "bubble", "active", "overlay", true)
	p := activePrefs()
	p.Meeting = true
	next.configure("after-rebuild", "private-account", p, false)
	expectContact(t, stale, "reminder", "meeting", "notification", false)
}

func TestContactBubbleLeaseRevokedBeforeEngineRuns(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	l := testLedger(t, &now)
	ticket := expectContact(t, l, "bubble", "queued", "overlay", true)
	lease := l.bubbleReceipt(ticket)
	if !l.mark(ticket.ContactIDs, "posted") || lease.Err() != nil {
		t.Fatal("no valid lease")
	}
	p := activePrefs()
	p.Bubbles = false
	if err := l.configure("session", "private-account", p, false); err != nil {
		t.Fatal(err)
	}
	if lease.Err() == nil || l.mark(ticket.ContactIDs, "shown") {
		t.Fatal("revoked bubble shown")
	}
}

func TestContactBridgePolicyRequiresCurrentLocalOwner(t *testing.T) {
	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	h := newScopeHost(nil)
	h.SetStageHub(newStageStateHub(nil))
	h.contacts = testLedger(t, &now)
	h.SyncQuote(QuoteProjection{Profile: "opaque", Subject: "live", Revision: 1, Kind: "bind", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	b := host.NewBridge(host.BridgeOptions{Host: h, UIProof: "trusted"})
	run := func(cmd host.ContactCommand, proof string) host.Response {
		msg, _ := json.Marshal(map[string]any{"id": "1", "op": "stage.syncState", "uiProof": proof, "args": host.StageStatePayload{Contact: &cmd}})
		data, ok := b.HandleMessage("http://localhost:8188", string(msg))
		var out host.Response
		if !ok || json.Unmarshal(data, &out) != nil {
			t.Fatal("missing response")
		}
		return out
	}
	p := activePrefs()
	cmd := host.ContactCommand{Op: "policy", Subject: "live", Prefs: &p}
	if run(cmd, "").OK || !run(cmd, "trusted").OK {
		t.Fatal("missing UI proof enforcement")
	}
	cmd = host.ContactCommand{Op: "invite", Subject: "live", ContactIDs: host.ContactIDs{OccurrenceID: "one"}}
	if !run(cmd, "trusted").OK {
		t.Fatal("failed local invitation")
	}
	st, _ := h.contacts.status()
	if st.Unread == nil {
		t.Fatal("no card")
	}
	cmd.Subject = "previous"
	if run(cmd, "trusted").OK {
		t.Fatal("stale subject")
	}
}

func TestContactSchedulerClockJumpAndLegacyCopy(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	at := now.Format(time.RFC3339)
	if !contactTimerDue(at, now) || contactTimerDue(at, now.Add(-time.Second)) || contactTimerDue(at, now.Add(time.Minute)) || contactTimerDue("bad", now) {
		t.Fatal("late or early timer")
	}
	l := testLedger(t, &now)
	path := l.path + ".legacy"
	if err := atomicWriteJSONFile(path, ".legacy-*", petCallState{PendingText: "old", LastText: "old"}); err != nil {
		t.Fatal(err)
	}
	s := newPetCallScheduler(petCallOptions{Ledger: l, StatePath: path})
	if err := s.Load(); err != nil || s.state.PendingText != "" || s.state.LastText != "" {
		t.Fatal("previous identity copy retained")
	}
	r := expectContact(t, l, "greeting", "one", "card", true)
	l.mark(r.ContactIDs, "posted")
	now = now.Add(4 * time.Hour)
	expectContact(t, l, "greeting", "two", "card", false)
	if !l.mark(r.ContactIDs, "accepted") {
		t.Fatal("original card lost")
	}
	expectContact(t, l, "greeting", "three", "card", true)
}
