package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

func TestStageSyncStateFocusWritesHubAndPreservesInCallSpeaking(t *testing.T) {
	hub := newStageStateHub(nil)
	sh := newScopeHost(nil)
	sh.SetStageHub(hub)
	bridge := host.NewBridge(host.BridgeOptions{Host: sh})

	// Initial state: not focusing, not busy.
	if snap := hub.Snapshot(); snap.Focus || snap.IsBusyForProactive() {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}

	// stage.syncState({focus: true}) writes Focus=true via Bridge -> ScopeHost -> StageStateHub.
	reply, ok := bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"f1","op":"stage.syncState","args":{"focus":true}}`)
	if !ok {
		t.Fatal("bridge dropped stage.syncState focus=true")
	}
	var resp host.Response
	if err := json.Unmarshal(reply, &resp); err != nil || !resp.OK {
		t.Fatalf("stage.syncState focus=true failed: %s", reply)
	}
	if snap := hub.Snapshot(); !snap.Focus || !snap.IsBusyForProactive() {
		t.Fatalf("expected Focus=true & IsBusyForProactive=true, got %+v", snap)
	}

	// Unrelated patch without focus field must keep Focus=true intact.
	_, ok = bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"f2","op":"stage.syncState","args":{"expression":"happy"}}`)
	if !ok {
		t.Fatal("bridge dropped expression patch")
	}
	if snap := hub.Snapshot(); !snap.Focus || snap.Expression != "happy" {
		t.Fatalf("expression patch clobbered Focus: %+v", snap)
	}

	// Turning Focus=false restores non-busy state when not inCall/speaking/recording.
	_, ok = bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"f3","op":"stage.syncState","args":{"focus":false}}`)
	if !ok {
		t.Fatal("bridge dropped stage.syncState focus=false")
	}
	if snap := hub.Snapshot(); snap.Focus || snap.IsBusyForProactive() {
		t.Fatalf("expected Focus=false & non-busy, got %+v", snap)
	}

	// Existing InCall/Speaking behavior remains intact when Focus=false.
	_, ok = bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"f4","op":"stage.syncState","args":{"inCall":true}}`)
	if !ok {
		t.Fatal("bridge dropped inCall=true")
	}
	if snap := hub.Snapshot(); snap.Focus || !snap.InCall || !snap.IsBusyForProactive() {
		t.Fatalf("expected InCall=true -> IsBusyForProactive=true, got %+v", snap)
	}
}

func TestPetBubbleSkipsDuringFocusAndResumesAfter(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	clock := newBubbleFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, loc))
	hub := newStageStateHub(nil)
	focusOn := true
	hub.ApplyPatch(host.StageStatePayload{Focus: &focusOn})

	cfg := config.DefaultSystemCapabilities().Fun.PetBubbles
	var shown []string

	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles-focus.json"),
		Config:    func() config.PetBubblesConfig { return cfg },
		Busy:      func() bool { return hub.Snapshot().IsBusyForProactive() },
		Focus:     func() bool { return hub.Snapshot().Focus },
		Show:      func(text, _ string, _ time.Duration) { shown = append(shown, text) },
		Now:       clock.Now,
		After:     clock.After,
		IntN:      func(int) int { return 0 },
	})
	defer sched.Close()
	sched.Start()

	// At 12:00 Focus=true -> skipped without touching LastFired/DayCount/config, rescheduled to 12:30.
	clock.Advance(time.Second)
	if len(shown) != 0 {
		t.Fatalf("must not emit bubble while Focus=true, got %+v", shown)
	}
	if !cfg.Enabled {
		t.Fatal("focus suppression must not mutate user PetBubbles.Enabled config")
	}
	st := sched.Snapshot()
	if st.FiredToday != 0 || st.LastFired["noon"] != "" {
		t.Fatalf("skipped bubble must not consume daily count or slot: %+v", st)
	}
	wantNext := time.Date(2026, 12, 29, 12, 30, 0, 0, loc).Format(time.RFC3339)
	if st.NextAt != wantNext {
		t.Fatalf("rescheduled NextAt = %q, want %q", st.NextAt, wantNext)
	}

	// End focus mode -> once 12:30 arrives, noon bubble fires normally.
	focusOff := false
	hub.ApplyPatch(host.StageStatePayload{Focus: &focusOff})
	clock.Advance(30 * time.Minute)
	if len(shown) != 1 {
		t.Fatalf("expected noon bubble after Focus ended, got %+v", shown)
	}
	if got := sched.Snapshot().LastFired["noon"]; got != "2026-12-29" {
		t.Fatalf("lastFired.noon = %q, want 2026-12-29", got)
	}
}

func TestPetCallSkipsDuringFocusAndResumesAfter(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	hub := newStageStateHub(nil)
	focusOn := true
	hub.ApplyPatch(host.StageStatePayload{Focus: &focusOn})

	cfg := config.DefaultSystemCapabilities().Fun.CallMe
	cfg.Enabled = true

	clock := newBubbleFakeClock(time.Date(2026, 12, 29, 10, 0, 0, 0, loc))
	var fired []petCallNotice

	sched := newPetCallScheduler(petCallOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-calls-focus.json"),
		Config:    func() config.CallMeConfig { return cfg },
		QuietHours: func() string {
			return config.DefaultSystemCapabilities().Fun.PetBubbles.QuietHours
		},
		Busy:      func() bool { return hub.Snapshot().IsBusyForProactive() },
		Focus:     func() bool { return hub.Snapshot().Focus },
		AgentName: func() string { return "牧濑红莉栖" },
		Fire:      func(n petCallNotice) error { fired = append(fired, n); return nil },
		Now:       clock.Now,
		After:     clock.After,
		IntN:      func(int) int { return 0 }, // deterministic earliest minute in window
	})
	defer sched.Close()
	sched.Start()

	// Scheduled for 10:00 while Focus=true -> skipped and rescheduled >= 10:10.
	firstTarget, err := time.Parse(time.RFC3339, sched.Snapshot().NextAt)
	if err != nil {
		t.Fatalf("parse initial NextAt: %v", err)
	}
	clock.Advance(firstTarget.Sub(clock.Now()) + time.Second)
	if len(fired) != 0 {
		t.Fatalf("must not deliver proactive call while Focus=true, got %+v", fired)
	}
	if !cfg.Enabled {
		t.Fatal("focus suppression must not mutate user CallMe.Enabled config")
	}
	resched, err := time.Parse(time.RFC3339, sched.Snapshot().NextAt)
	if err != nil {
		t.Fatalf("parse rescheduled NextAt: %v", err)
	}
	if !resched.After(firstTarget) {
		t.Fatalf("expected rescheduled call after %s, got %s", firstTarget, resched)
	}

	// End focus mode -> rescheduled call fires normally.
	focusOff := false
	hub.ApplyPatch(host.StageStatePayload{Focus: &focusOff})
	clock.Advance(resched.Sub(clock.Now()) + time.Second)
	if len(fired) != 1 {
		t.Fatalf("expected proactive call after Focus ended, got %d (%+v)", len(fired), fired)
	}
	if sched.Snapshot().FiredToday != 1 {
		t.Fatalf("FiredToday = %d, want 1", sched.Snapshot().FiredToday)
	}
}
