package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/companion"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/memory"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

func TestSmallThingsSurviveActivityWindow(t *testing.T) {
	const id = "smallthing-2027-01-02-st-window-tea"
	x := companion.Snapshot{}
	x.State.CompletedIDs = map[string]bool{id: true, "smallthing-deleted": true}
	x.State.Activities = []companion.Activity{
		{ID: id, Kind: "egg", Result: 1},
		{ID: "smallthing-not-an-egg", Kind: "music", Result: 1},
		{ID: "quiz-correct-old", Kind: "egg", Result: 1},
	}
	for range 32 {
		x.State.Activities = append(x.State.Activities, companion.Activity{Kind: "pet", Result: 1})
	}
	view := companionView(x, false)
	if len(view["activities"].([]companion.Activity)) != 32 {
		t.Fatal("unexpected change to activity window")
	}
	if ids, _ := view["smallThingIds"].([]string); len(ids) != 1 || ids[0] != id {
		t.Fatalf("unexpected small thing IDs: %v", ids)
	}
	x.State.Activities = x.State.Activities[1:]
	if _, ok := companionView(x, false)["smallThingIds"]; ok {
		t.Fatal("deleted small thing resurfaced")
	}
}

func testProfile(t *testing.T) (*ScopeHost, *config.MemorySecretStore, string) {
	t.Helper()
	root := t.TempDir()
	h := newScopeHost(nil)
	r := &h.profiles
	r.hub = newStageStateHub(nil)
	r.broker = host.NewPermissionBroker("linux", nil, nil, nil)
	r.registry = mcp.NewRegistry()
	mcp.RegisterMemoryTools(r.registry, r, r)
	secure := config.NewMemorySecretStore()
	r.bind(t.Context(), root, strings.Repeat("a", 64), secure)
	if r.current.Load() == nil {
		t.Fatal("unbound")
	}
	return h, secure, root
}
func TestProfileKeys(t *testing.T) {
	h, secure, root := testProfile(t)
	r := &h.profiles
	s := r.current.Load()
	a := s.principal.ProfileID
	k, err := provision(root, a, secure)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := k.Key(t.Context(), a)
	c, _ := k.get("companion.v1")
	receipt, _ := k.ReceiptKey()
	if bytes.Equal(c, m) || bytes.Equal(m, receipt) || bytes.Equal(receipt, c) {
		t.Fatal("keys not separated")
	}
	if _, e := k.Key(t.Context(), strings.Repeat("b", 64)); e == nil {
		t.Fatal("wrong subject")
	}
	if _, e := provision(root, "username", secure); e == nil {
		t.Fatal("clear account")
	}
	for i, op := range []string{"resume", "choose"} {
		h.ProfileData(t.Context(), host.ProfileRequest{Session: s.principal.SessionID, Action: op, Revision: uint64(i), Value: "quiz"})
	}
	if snap := r.hub.Snapshot(); snap.CompanionRevision != 2 || snap.CompanionStep != "继续答题" || digestForWidget(snap).companionRevision != 2 {
		t.Fatal(snap)
	}
	r.bind(t.Context(), root, strings.Repeat("b", 64), secure)
	if s.ctx.Err() == nil || r.hub.Snapshot().CompanionRevision != 0 {
		t.Fatal("stale")
	}
	if h.ProfileData(t.Context(), host.ProfileRequest{Action: "snapshot", Session: s.principal.SessionID}).(memory.Object)["ok"] == true {
		t.Fatal("wrong account")
	}
	secure.Delete("companion.v1." + a)
	if _, e := provision(root, a, secure); e == nil {
		t.Fatal("replaced key")
	}
}
func TestProfileMCP(t *testing.T) {
	h, _, _ := testProfile(t)
	r := &h.profiles
	page, cancel := context.WithCancel(t.Context())
	defer cancel()
	id := r.current.Load().principal.SessionID
	const connection = "99999999-0000-4000-a000-000000000000"
	bind := r.bindMemory(connection)
	q := func(action, value string, m memory.Migration) memory.Object {
		return h.ProfileData(page, host.ProfileRequest{Connection: connection, Action: action, Session: id, Value: value, Migration: m}).(memory.Object)
	}
	if len(r.registry.List()) != 0 {
		t.Fatal("premature")
	}
	data := []byte(`{"manifest":{"schemaVersion":2,"exportedAt":"2027-01-01T00:00:00.000Z","entries":[]},"files":[]}`)
	m := memory.Migration{ID: "00000000-0000-4000-a000-000000000000", Count: 1, Data: data}
	items, _ := memory.Inventory(map[string][]byte{"memories/user.md": data})
	m.SHA256 = items[0].SHA256
	if q("chunk", "", m)["ok"] == true {
		t.Fatal("unclaimed")
	}
	for _, op := range []string{"claim", "chunk", "publish", "grant"} {
		if got := q(op, m.ID, m); got["ok"] != true {
			t.Fatal(op, got)
		}
	}
	if len(r.registry.List()) != 7 {
		t.Fatal(r.registry.List())
	}
	write := func(ctx context.Context) bool {
		res, e := r.registry.Call(ctx, "memory_write", json.RawMessage(`{"path":"memories/notes.md","requestId":"request_000000001","content":"local","ifRevision":0}`))
		return e == nil && !res.IsError
	}
	if write(bind(page)) {
		t.Fatal("read-only")
	}
	q("grant", "append", m)
	if write(page) || write(r.bindMemory("wrong")(page)) {
		t.Fatal("unbound connection")
	}
	if !write(bind(page)) {
		t.Fatal("grant")
	}
	cancel()
	if len(r.registry.List()) != 0 {
		t.Fatal("stale tools")
	}
}
func TestNativeCompanionSources(t *testing.T) {
	h, _, _ := testProfile(t)
	r := &h.profiles
	s := r.current.Load()
	s.progress.Resume(t.Context(), 0)
	ctrl := newMobileVideoWatchController(mobileVideoWatchOptions{Profiles: r, Supported: true})
	ctrl.videoOwner = s
	ctrl.leaseUntil = time.Now().Add(time.Hour)
	snap := platform.UsageStatsSnapshot{Enabled: true, PermissionGranted: true, Permission: "granted", TodayVideoSeconds: 120}
	ctrl.HandleUsageUpdate(snap)
	snap.TodayVideoSeconds += 60
	ctrl.HandleUsageUpdate(snap)
	wait := func(check func(companion.Snapshot) bool) {
		t.Helper()
		for range 300 {
			if x, e := s.progress.Read(t.Context()); e == nil && check(x) {
				return
			}
			time.Sleep(time.Millisecond * 5)
		}
		t.Fatal("progress missing")
	}
	wait(func(x companion.Snapshot) bool { return x.Days.Counters["video"] == 60 })
	snap.Permission = "denied"
	ctrl.HandleUsageUpdate(snap)
	wait(func(x companion.Snapshot) bool { return x.Days.Counters["video"] == 0 })
	r.call("123", true)
	r.call("456", false)
	wait(func(x companion.Snapshot) bool {
		return x.Days.Counters["answered"] == 1 && x.Days.Counters["missed"] == 1
	})
}

func TestFirstNativeActivityAndLeaseIsolation(t *testing.T) {
	h, _, _ := testProfile(t)
	r := &h.profiles
	s := r.current.Load()
	request := func(action string) memory.Object {
		return h.ProfileData(t.Context(), host.ProfileRequest{Session: s.principal.SessionID, Action: action}).(memory.Object)
	}
	event := companion.Event{EventID: "first", ActivityID: "call-1", Kind: "answered", Source: "call", Result: 1, At: time.Now().UnixMilli(), Zone: "Local"}
	r.record(s, event)
	if q := request("snapshot"); q["pending"] != true || q["revision"] != uint64(0) {
		t.Fatal(q)
	}
	if q := request("resume"); q["days"].(companion.Days).Counters["answered"] != 1 {
		t.Fatal(q)
	}
	event.Kind, event.Source, event.Result, event.EventID, event.ActivityID = "video", "video", 60, "second", "previous-lease"
	r.record(s, event)
	ctrl := newMobileVideoWatchController(mobileVideoWatchOptions{Profiles: r, Supported: true})
	h.SetVideoWatchController(ctrl)
	ctrl.setLease(time.Hour)
	defer ctrl.setLease(0)
	ctrl.HandleUsageUpdate(platform.UsageStatsSnapshot{Enabled: true, Permission: "granted", PermissionGranted: true, TodayVideoSeconds: 300})
	if q := request("snapshot"); q["days"].(companion.Days).Counters["video"] != 0 {
		t.Fatal(q)
	}
}

func TestProgressForTransfer(t *testing.T) {
	h, _, _ := testProfile(t)
	s := h.profiles.current.Load()
	if _, err := s.progress.Resume(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"video", "focus", "music", "answered"} {
		e := companion.Event{EventID: k, ActivityID: "private-" + k, Kind: k, Source: k, Result: 60, At: time.Now().UnixMilli(), Zone: "UTC"}
		if k == "answered" {
			e.Source = "call"
			e.Result = 1
		}
		h.profiles.record(s, e)
	}
	progress := func() memory.Object {
		q := h.ProfileData(t.Context(), host.ProfileRequest{Session: s.principal.SessionID, Action: "progress"}).(memory.Object)
		b, _ := json.Marshal(q)
		if bytes.Contains(b, []byte("private")) || bytes.Contains(b, []byte("video")) || bytes.Contains(b, []byte("answered")) {
			t.Fatal(string(b))
		}
		return q["progress"].(memory.Object)
	}
	if summary := progress(); summary["completed"] != 2 || summary["focusSeconds"] != 60 || summary["musicSeconds"] != 60 {
		t.Fatal(summary)
	}
	if _, err := s.progress.Delete(t.Context(), 5, "private-focus"); err != nil {
		t.Fatal(err)
	}
	if summary := progress(); summary["completed"] != 1 || summary["focusSeconds"] != 0 {
		t.Fatal(summary)
	}
}

func TestMemoryBusinessReceiptsThroughProfile(t *testing.T) {
	h, secure, root := testProfile(t)
	ctx := t.Context()
	r := &h.profiles
	s := r.current.Load()
	const conn = "99999999-0000-4000-a000-000000000000"
	data := []byte(`{"manifest":{"schemaVersion":2,"exportedAt":"2027-01-01T00:00:00.000Z","entries":[]},"files":[]}`)
	items, _ := memory.Inventory(map[string][]byte{"memories/user.md": data})
	m := memory.Migration{ID: "00000000-0000-4000-a000-000000000000", Count: 1, Data: data, SHA256: items[0].SHA256}
	for _, action := range []string{"claim", "chunk", "publish", "grant"} {
		value := m.ID
		if action == "grant" {
			value = "append"
		}
		if res := h.ProfileData(ctx, host.ProfileRequest{Session: s.principal.SessionID, Action: action, Value: value, Migration: m, Connection: conn}).(memory.Object); res["ok"] != true {
			t.Fatal(action, res)
		}
	}
	changed := 0
	r.hub.emit = func(name string, _ any) {
		if name == "archive.changed" {
			changed++
		}
	}
	const create = `{"path":"memories/notes.md","requestId":"request_000000001","content":"first","ifRevision":0}`
	write := func(c context.Context, input, code string) string {
		t.Helper()
		res, err := r.registry.Call(c, "memory_write", json.RawMessage(input))
		text := mcp.ResultText(res)
		var out memory.Object
		if err != nil || json.Unmarshal([]byte(text), &out) != nil || res.IsError != (code != "") || code != "" && out["code"] != code {
			t.Fatal("MCP receipt", code, err)
		}
		return text
	}
	orig := r.bindMemory(conn)(ctx)
	first := write(orig, create, "")
	write(orig, strings.Replace(create, "first", "different", 1), "CONFLICT")
	if write(orig, create, "") != first || changed != 1 {
		t.Fatal("duplicate change event")
	}
	r.bind(ctx, root, s.principal.ProfileID, secure)
	next := r.current.Load()
	for _, action := range []string{"status", "grant"} {
		if res := h.ProfileData(ctx, host.ProfileRequest{Session: next.principal.SessionID, Action: action, Value: "append", Connection: conn}).(memory.Object); res["ok"] != true {
			t.Fatal(res)
		}
	}
	write(orig, create, "FORBIDDEN")
	if write(r.bindMemory(conn)(ctx), create, "") != first || changed != 1 {
		t.Fatal("replayed side effect after rebind")
	}
	// A different actor needs its own confirmation even with the same ID.
	q := host.ProfileRequest{Session: next.principal.SessionID, Tool: "memory_write", Action: "write", Input: json.RawMessage(strings.Replace(create, `"ifRevision":0`, `"ifRevision":2`, 1))}
	ui := func(code string) string {
		t.Helper()
		raw := h.ProfileData(ctx, q).(json.RawMessage)
		var out memory.Object
		if json.Unmarshal(raw, &out) != nil || code == "" && out["ok"] != true || code != "" && out["code"] != code {
			t.Fatal("ui receipt", code)
		}
		return string(raw)
	}
	ui("NEED_CONFIRMATION")
	q.Action = "approve"
	committed := ui("")
	q.Action = "write"
	if ui("") != committed {
		t.Fatal("UI replay")
	}
	q.Input = bytes.Replace(q.Input, []byte("first"), []byte("different"), 1)
	ui("CONFLICT")
	if err := secure.Delete("receipt.v2." + next.principal.ProfileID); err != nil {
		t.Fatal(err)
	}
	ui("LOCKED")
	if _, err := provision(root, next.principal.ProfileID, secure); err != memory.Code("LOCKED") {
		t.Fatal("missing receipt key was replaced")
	}
}
