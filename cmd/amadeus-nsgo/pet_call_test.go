//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

// callTestNotification is a tiny alias so the test reads close to the code.

func enabledCallMeConfig() func() config.CallMeConfig {
	cfg := config.DefaultSystemCapabilities().Fun.CallMe
	cfg.Enabled = true
	return func() config.CallMeConfig { return cfg }
}

func callSchedulerAt(t *testing.T, start time.Time, mutate func(o *petCallOptions)) (*petCallScheduler, *bubbleFakeClock, *[]petCallNotice) {
	t.Helper()
	loc := time.FixedZone("CST", 8*3600)
	clock := newBubbleFakeClock(start.In(loc))
	fired := &[]petCallNotice{}
	opts := petCallOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-calls.json"),
		Config:    enabledCallMeConfig(),
		AgentName: func() string { return "牧濑红莉栖" },
		Fire: func(n petCallNotice) error {
			*fired = append(*fired, n)
			return nil
		},
		Now:   clock.Now,
		After: clock.After,
		IntN:  func(int) int { return 0 },
	}
	if mutate != nil {
		mutate(&opts)
	}
	sched := newPetCallScheduler(opts)
	t.Cleanup(sched.Close)
	return sched, clock, fired
}

func TestPetCallQuotesCopy(t *testing.T) {
	if len(builtinPetCallQuotes) < 3 || len(builtinPetCallQuotes) > 5 {
		t.Fatalf("builtinPetCallQuotes has %d lines, want 3..5", len(builtinPetCallQuotes))
	}
	seen := map[string]bool{}
	for i, q := range builtinPetCallQuotes {
		if !petCallBodyWithinLimit(q) {
			t.Errorf("call line %d must be 1..40 runes: %q (%d)", i, q, utf8.RuneCountInString(q))
		}
		if seen[q] {
			t.Errorf("duplicate call line %q", q)
		}
		seen[q] = true
	}
	// pickPetCallQuote avoids the previous line.
	for _, last := range builtinPetCallQuotes {
		for pick := 0; pick < 4; pick++ {
			if got := pickPetCallQuote(last, func(n int) int { return pick % n }); got == last {
				t.Fatalf("pickPetCallQuote repeated %q", last)
			}
		}
	}
	// defaultPetCallNotice: title = role name (fallback Kurisu), body = her voice.
	title, body := defaultPetCallNotice("")
	if title != "牧濑红莉栖" {
		t.Fatalf("default call title = %q, want 牧濑红莉栖", title)
	}
	if !seen[body] {
		t.Fatalf("default call body %q is not a built-in line", body)
	}
	if title2, _ := defaultPetCallNotice("助手酱"); title2 != "助手酱" {
		t.Fatalf("custom role name title = %q", title2)
	}
}

func TestPetCallFiresOncePerDayInsideWakingWindow(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	sched, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 0, 0, 0, loc), nil)
	sched.Start()

	// Nothing fires before the window opens at 10:00.
	clock.Advance(time.Hour - time.Second)
	if len(*fired) != 0 {
		t.Fatalf("call fired before 10:00: %+v", *fired)
	}
	// Walk through the whole day (until 23:59) minute by minute: exactly one call.
	for clock.Now().Format("2006-01-02") == "2026-12-28" && clock.Now().Hour() < 24 {
		if clock.Now().Hour() == 23 && clock.Now().Minute() == 59 {
			break
		}
		clock.Advance(time.Minute)
	}
	if got := clock.Now().Format("2006-01-02 15:04"); got != "2026-12-28 23:59" {
		t.Fatalf("clock at %s, want 2026-12-28 23:59", got)
	}
	if len(*fired) != 1 {
		t.Fatalf("expected exactly 1 call on the day, got %d: %+v", len(*fired), *fired)
	}
	n := (*fired)[0]
	if n.Title != "牧濑红莉栖" || n.Body == "" || n.Reason != "想听听你的声音" {
		t.Fatalf("unexpected call copy: %+v", n)
	}
	st := sched.Snapshot()
	last, err := time.Parse(time.RFC3339, st.LastFired)
	if err != nil {
		t.Fatalf("LastFired %q not RFC3339: %v", st.LastFired, err)
	}
	if last.Hour() < 10 || last.Hour() >= 21 {
		t.Fatalf("call fired outside the 10:00–21:00 window: %s", last.Format("15:04"))
	}
	if st.FiredToday != 1 {
		t.Fatalf("FiredToday = %d, want 1", st.FiredToday)
	}
	next, err := time.Parse(time.RFC3339, st.NextAt)
	if err != nil {
		t.Fatalf("NextAt %q not RFC3339: %v", st.NextAt, err)
	}
	if next.Day() != 29 || next.Hour() < 10 || next.Hour() >= 21 {
		t.Fatalf("next call must be inside tomorrow's window, got %s", next.Format("2006-01-02 15:04"))
	}
	// Next day: one more call, then still one per day.
	for i := 0; i < 24*60; i++ {
		clock.Advance(time.Minute)
	}
	if len(*fired) != 2 {
		t.Fatalf("expected 2 calls after 2 days, got %d", len(*fired))
	}
	if (*fired)[0].Body == (*fired)[1].Body {
		t.Fatalf("consecutive calls repeated the same line: %q", (*fired)[0].Body)
	}
}

func TestPetCallMaximumPerDayAndMinimumGap(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// maxPerDay=2, minGapHours=3: the second call must come ≥3h after the first.
	sched, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 59, 0, 0, loc), func(o *petCallOptions) {
		cfg := config.DefaultSystemCapabilities().Fun.CallMe
		cfg.Enabled, cfg.MaxPerDay, cfg.MinGapHours = true, 2, 3
		o.Config = func() config.CallMeConfig { return cfg }
		_ = o
	})
	sched.Start()
	for i := 0; i < 24*60; i++ {
		clock.Advance(time.Minute)
	}
	if len(*fired) != 2 {
		t.Fatalf("expected 2 calls with maxPerDay=2, got %d", len(*fired))
	}
	st := sched.Snapshot()
	times := []time.Time{}
	for _, h := range sched.state.History {
		at, err := time.Parse(time.RFC3339, h.At)
		if err != nil {
			t.Fatal(err)
		}
		times = append(times, at)
	}
	if len(times) != 2 || times[1].Before(times[0].Add(3*time.Hour)) {
		t.Fatalf("calls violated minGapHours=3: %v (lastFired=%s)", times, st.LastFired)
	}

	// maxPerDay=1 over three days: never more than 1 per bubble day, and at
	// least minGapHours (6h) apart.
	sched2, clock2, fired2 := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 59, 0, 0, loc), nil)
	sched2.Start()
	perDay := map[string]int{}
	var prev time.Time
	for i := 0; i < 3*24*60; i++ {
		before := len(*fired2)
		clock2.Advance(time.Minute)
		if len(*fired2) > before {
			at := clock2.Now()
			perDay[petCallDayKey(at)]++
			if !prev.IsZero() && at.Sub(prev) < 6*time.Hour {
				t.Fatalf("calls too close: %s after %s", at, prev)
			}
			prev = at
		}
	}
	if len(*fired2) != 3 {
		t.Fatalf("expected 3 calls over 3 days, got %d", len(*fired2))
	}
	for day, n := range perDay {
		if n > 1 {
			t.Fatalf("day %s got %d calls, maxPerDay=1", day, n)
		}
	}
}

func TestPetCallDisabledNeverFires(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	sched, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 59, 0, 0, loc), func(o *petCallOptions) {
		cfg := config.DefaultSystemCapabilities().Fun.CallMe
		o.Config = func() config.CallMeConfig { return cfg } // default: disabled
	})
	sched.Start()
	for i := 0; i < 24*60; i++ {
		clock.Advance(time.Minute)
	}
	if len(*fired) != 0 {
		t.Fatalf("disabled callMe must never fire, got %+v", *fired)
	}
	if st := sched.Snapshot(); st.NextAt != "" {
		t.Fatalf("disabled callMe must clear nextAt, got %q", st.NextAt)
	}

	// Enabling live (ReloadConfig) arms a call; disabling again cancels it.
	sched2, clock2, fired2 := callSchedulerAt(t, time.Date(2026, 12, 28, 10, 0, 0, 0, loc), func(o *petCallOptions) {
		cfg := config.DefaultSystemCapabilities().Fun.CallMe
		o.Config = func() config.CallMeConfig { return cfg }
	})
	sched2.Start()
	cfg := config.DefaultSystemCapabilities().Fun.CallMe
	cfg.Enabled = true
	sched2.configFn = func() config.CallMeConfig { return cfg }
	sched2.ReloadConfig()
	if st := sched2.Snapshot(); st.NextAt == "" {
		t.Fatal("enabling callMe live must arm a call")
	}
	cfg.Enabled = false
	sched2.ReloadConfig()
	clock2.Advance(2 * time.Hour)
	if len(*fired2) != 0 {
		t.Fatalf("call fired after disabling: %+v", *fired2)
	}
}

func TestPetCallSkipsQuietHours(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// Quiet hours 00:00–12:00 cover half the waking window: the call can only
	// land 12:00–21:00.
	sched, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 59, 0, 0, loc), func(o *petCallOptions) {
		o.QuietHours = func() string { return "00:00-12:00" }
	})
	sched.Start()
	for i := 0; i < 24*60; i++ {
		clock.Advance(time.Minute)
	}
	if len(*fired) != 1 {
		t.Fatalf("expected 1 call, got %d", len(*fired))
	}
	at, _ := time.Parse(time.RFC3339, sched.Snapshot().LastFired)
	if at.Hour() < 12 || at.Hour() >= 21 {
		t.Fatalf("call fired inside quiet hours: %s", at.Format("15:04"))
	}

	// Quiet hours cover the entire waking window: no call at all that day.
	sched2, clock2, fired2 := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 59, 0, 0, loc), func(o *petCallOptions) {
		o.QuietHours = func() string { return "00:00-23:59" }
	})
	sched2.Start()
	for i := 0; i < 12*60; i++ {
		clock2.Advance(time.Minute)
	}
	if len(*fired2) != 0 {
		t.Fatalf("call fired although quiet hours cover the window: %+v", *fired2)
	}
}

func TestPetCallSkipsBusyAndReschedules(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	busy := false
	sched, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 59, 0, 0, loc), func(o *petCallOptions) {
		o.Busy = func() bool { return busy }
	})
	sched.Start()

	// The call moment arrives while she is speaking / in a call → skipped.
	next, err := time.Parse(time.RFC3339, sched.Snapshot().NextAt)
	if err != nil {
		t.Fatal(err)
	}
	busy = true
	clock.SetNow(next)
	if len(*fired) != 0 {
		t.Fatalf("call must be skipped while busy, got %+v", *fired)
	}
	if st := sched.Snapshot(); st.NextAt == "" || st.FiredToday != 0 {
		t.Fatalf("busy call must be re-scheduled, got %+v", st)
	}
	resched, _ := time.Parse(time.RFC3339, sched.Snapshot().NextAt)
	if !resched.After(next) || resched.Hour() >= 21 {
		t.Fatalf("rescheduled call must be later and still in today's window, got %s (was %s)",
			resched.Format("15:04"), next.Format("15:04"))
	}
	// Still busy when the retry moment comes: skipped again.
	clock.SetNow(resched)
	if len(*fired) != 0 {
		t.Fatalf("call must stay skipped while busy, got %+v", *fired)
	}
	// Busy ends: the next retry (or a later moment today) fires.
	busy = false
	for i := 0; i < 12*60 && len(*fired) == 0; i++ {
		clock.Advance(time.Minute)
	}
	if len(*fired) != 1 {
		t.Fatalf("call must fire after busy ends, got %d", len(*fired))
	}
	at, _ := time.Parse(time.RFC3339, sched.Snapshot().LastFired)
	if at.Before(resched) || at.Hour() >= 21 {
		t.Fatalf("call after busy fired at %s", at.Format("15:04"))
	}

	// Busy for the rest of the day: skipped, re-armed for tomorrow.
	busyUntil := time.Date(2026, 12, 28, 21, 1, 0, 0, loc)
	var clock2 *bubbleFakeClock
	sched2, c2, fired2 := callSchedulerAt(t, time.Date(2026, 12, 28, 9, 59, 0, 0, loc), func(o *petCallOptions) {
		o.Busy = func() bool { return clock2.Now().Before(busyUntil) }
	})
	clock2 = c2
	sched2.Start()
	for i := 0; i < 12*60; i++ {
		clock2.Advance(time.Minute)
	}
	if len(*fired2) != 0 {
		t.Fatalf("busy all day: call must be skipped, got %+v", *fired2)
	}
	st := sched2.Snapshot()
	tomorrow, err := time.Parse(time.RFC3339, st.NextAt)
	if err != nil {
		t.Fatal(err)
	}
	if tomorrow.Day() != 29 || tomorrow.Hour() < 10 || tomorrow.Hour() >= 21 {
		t.Fatalf("after a busy day the call must move to tomorrow's window, got %s", tomorrow.Format("2006-01-02 15:04"))
	}
}

func TestPetCallDedupeRepeatDelivery(t *testing.T) {
	// deliverPetCall drops a repeat within the dedupe window (e.g. a press
	// racing the in-app card), so one call never lands twice.
	var cx *core.Scope
	var hub *StageStateHub
	app := nsgotest.Start(t, func(cx0 *core.Scope) core.Node {
		hub = newStageStateHub(cx0)
		authorizeTestQuotes(t, hub)
		cx = cx0
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.Size(400, 300))
	app.NotificationPermission = core.NotificationsGranted
	if petCallInAppFront(cx) {
		t.Fatal("headless app scope must not report in-app front")
	}
	petCallDeliverMu.Lock()
	petCallLastDeliver = time.Time{}
	petCallDeliverMu.Unlock()
	for range 2 {
		if err := deliverPetCall(cx, hub, func(string, any) {}, petCallNotice{Title: "牧濑红莉栖", Body: "喂？方便说两句吗。"}); err != nil {
			t.Fatalf("deliverPetCall: %v", err)
		}
	}
	for range 100 {
		app.Advance(20 * time.Millisecond)
		if len(app.Notifications) > 0 {
			break
		}
	}
	app.Settle()
	if len(app.Notifications) != 1 {
		t.Fatalf("two back-to-back deliveries must show one notification, got %d", len(app.Notifications))
	}
	// An empty body is ignored entirely.
	petCallDeliverMu.Lock()
	petCallLastDeliver = time.Time{}
	petCallDeliverMu.Unlock()
	if err := deliverPetCall(cx, hub, func(string, any) {}, petCallNotice{Title: "牧濑红莉栖"}); err != nil {
		t.Fatal(err)
	}
	for range 50 {
		app.Advance(20 * time.Millisecond)
	}
	app.Settle()
	if len(app.Notifications) != 1 {
		t.Fatalf("empty-body call must not show a notification, got %d", len(app.Notifications))
	}
}

func TestPetCallStatePersistsAcrossRestart(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	statePath := filepath.Join(t.TempDir(), "pet-calls.json")
	clock := newBubbleFakeClock(time.Date(2026, 12, 28, 10, 0, 0, 0, loc))
	fired := 0
	newSched := func() *petCallScheduler {
		return newPetCallScheduler(petCallOptions{
			StatePath: statePath,
			Config:    enabledCallMeConfig(),
			Fire:      func(petCallNotice) error { fired++; return nil },
			Now:       clock.Now,
			After:     clock.After,
			IntN:      func(int) int { return 3 },
		})
	}

	s1 := newSched()
	s1.Start()
	next1 := s1.Snapshot().NextAt
	if next1 == "" {
		t.Fatal("first start must arm a call")
	}
	clock.Advance(time.Hour)
	for i := 0; i < 24*60 && fired == 0; i++ {
		clock.Advance(time.Minute)
	}
	if fired != 1 {
		t.Fatalf("expected 1 call, got %d", fired)
	}
	nextAfter := s1.Snapshot().NextAt
	lastFired := s1.Snapshot().LastFired
	s1.Close()

	// Raw file is valid JSON at the requested path.
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("state file: %v", err)
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		t.Fatalf("state file must be persisted JSON, got %q", raw)
	}

	// Restart: the same future nextAt is reused (no second call today).
	s2 := newSched()
	s2.Start()
	if got := s2.Snapshot().NextAt; got != nextAfter {
		t.Fatalf("restart changed nextAt: %q -> %q", nextAfter, got)
	}
	if got := s2.Snapshot().LastFired; got != lastFired {
		t.Fatalf("restart lost lastFired: %q", got)
	}
	if got := s2.Snapshot().FiredToday; got != 1 {
		t.Fatalf("restart lost FiredToday: %d", got)
	}
	if fired != 1 {
		t.Fatalf("restart must not fire again today, fired=%d", fired)
	}
}

func TestPetCallWakingWindowValidationFallbacks(t *testing.T) {
	sm, em, ok := parseCallWindow("10:00-21:00")
	if !ok || sm != 10*60 || em != 21*60 {
		t.Fatalf("parseCallWindow default = (%d,%d,%v)", sm, em, ok)
	}
	// Garbage falls back to the default window.
	if sm, em, ok := parseCallWindow("nope"); !ok || sm != 10*60 || em != 21*60 {
		t.Fatalf("parseCallWindow(garbage) = (%d,%d,%v)", sm, em, ok)
	}
	// Equal bounds are not a window: fall back to the default.
	if sm, em, ok := parseCallWindow("10:00-10:00"); !ok || sm != 10*60 || em != 21*60 {
		t.Fatalf("parseCallWindow(empty) = (%d,%d,%v)", sm, em, ok)
	}
	if inCallWindow(time.Date(2026, 12, 28, 9, 59, 0, 0, time.UTC), 10*60, 21*60) {
		t.Fatal("09:59 must be outside 10:00-21:00")
	}
	if !inCallWindow(time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC), 10*60, 21*60) {
		t.Fatal("10:00 must be inside 10:00-21:00")
	}
	if inCallWindow(time.Date(2026, 12, 28, 21, 0, 0, 0, time.UTC), 10*60, 21*60) {
		t.Fatal("21:00 must be outside 10:00-21:00")
	}
}

// crossMidnightCallConfig enables callMe with the given waking window and no
// quiet hours, so the 00:00–01:59 hard rule (petBubbleDayStartHour) is the
// only thing shaping the window.
func crossMidnightCallConfig(window string) func() config.CallMeConfig {
	cfg := config.DefaultSystemCapabilities().Fun.CallMe
	cfg.Enabled = true
	cfg.WakingHours = window
	return func() config.CallMeConfig { return cfg }
}

func TestPetCallCrossMidnightWindowFiresInCallablePart(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// 23:00–02:00 crosses midnight: the part after 02:00 lies inside the
	// 02:00–01:59 bubble day and the 23:00–23:59 part is callable. Before the
	// fix the random draw kept landing at 00:30, which the 00:00–01:59 hard
	// rule rejected, and the scheduler produced 0 calls.
	sched, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 7, 0, 0, 0, loc), func(o *petCallOptions) {
		o.Config = crossMidnightCallConfig("23:00-02:00")
		o.QuietHours = func() string { return "00:00-00:00" }
		o.IntN = func(n int) int { return n / 2 }
	})
	sched.Start()
	next, err := time.Parse(time.RFC3339, sched.Snapshot().NextAt)
	if err != nil {
		t.Fatalf("NextAt %q not RFC3339: %v", sched.Snapshot().NextAt, err)
	}
	if next.Hour() != 23 || next.Day() != 28 {
		t.Fatalf("first 23:00–02:00 call must be inside 23:00–23:59, got %s", next.Format("2006-01-02 15:04"))
	}
	for i := 0; i < 2*24*60; i++ {
		clock.Advance(time.Minute)
	}
	if len(*fired) != 2 {
		t.Fatalf("expected one call per night over 2 nights, got %d: %+v", len(*fired), *fired)
	}
	for i, h := range sched.state.History {
		at, err := time.Parse(time.RFC3339, h.At)
		if err != nil {
			t.Fatal(err)
		}
		if at.Hour() != 23 {
			t.Fatalf("call %d at %s: a 23:00–02:00 call must fall in 23:00–23:59 (00:00–01:59 is never callable)", i, at.Format("2006-01-02 15:04"))
		}
	}
}

func TestPetCallCrossMidnightWindowTailAfter02(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// The after-02:00 tail is callable: a window starting at 01:00 has its
	// 01:00–01:59 part inside the gap, so its callable part is 02:00–end.
	// The draw must land there — never in 00:00–01:59.
	for _, intn := range []func(int) int{
		func(n int) int { return 0 },     // first minute of the callable part
		func(n int) int { return n / 2 }, // a middle minute
		func(n int) int { return n - 1 }, // last minute
	} {
		cfgTail := config.DefaultSystemCapabilities().Fun.CallMe
		cfgTail.Enabled, cfgTail.WakingHours = true, "01:00-05:00"
		tail, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 7, 0, 0, 0, loc), func(o *petCallOptions) {
			o.Config = func() config.CallMeConfig { return cfgTail }
			o.QuietHours = func() string { return "00:00-00:00" }
			o.IntN = intn
		})
		tail.Start()
		at, err := time.Parse(time.RFC3339, tail.Snapshot().NextAt)
		if err != nil {
			t.Fatalf("NextAt %q not RFC3339: %v", tail.Snapshot().NextAt, err)
		}
		if at.Hour() < 2 || at.Hour() >= 5 || at.Day() != 29 {
			t.Fatalf("draw of 01:00–05:00 = %s, want 2026-12-29 02:00–04:59", at.Format("2006-01-02 15:04"))
		}
		for i := 0; i < 24*60 && len(*fired) == 0; i++ {
			clock.Advance(time.Minute)
		}
		if len(*fired) != 1 {
			t.Fatalf("expected the tail call to fire once, got %d", len(*fired))
		}
		if h := tail.state.History[0]; h.At != at.Format(time.RFC3339) {
			t.Fatalf("tail call fired at %s, want %s", h.At, at.Format(time.RFC3339))
		}
	}
}

func TestPetCallWindowWhollyInsideHardGapNeverSpins(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// A window wholly inside 00:00–01:59 (00:30–01:30) has no callable minute
	// (the shared 02:00 bubble-day boundary). It must never fire and must not
	// re-arm itself every minute: advancing the clock an hour stays cheap.
	sched, clock, fired := callSchedulerAt(t, time.Date(2026, 12, 28, 0, 10, 0, 0, loc), func(o *petCallOptions) {
		o.Config = crossMidnightCallConfig("00:30-01:30")
		o.QuietHours = func() string { return "00:00-00:00" }
		o.IntN = func(n int) int { return n / 2 }
	})
	sched.Start()
	armed := 0
	for i := 0; i < 6*60; i++ {
		before := sched.Snapshot().NextAt
		clock.Advance(time.Minute)
		if sched.Snapshot().NextAt != before {
			armed++
		}
	}
	if len(*fired) != 0 {
		t.Fatalf("window wholly inside 00:00–01:59 must never fire, got %+v", *fired)
	}
	if armed > 3 {
		t.Fatalf("scheduler re-armed %d times in 6 hours for an uncallable window (spinning)", armed)
	}
}

func TestPetCallRestoredNextAtUnchangedOnRestartAfterFire(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// After today's call the daily cap is reached: the persisted nextAt points
	// at tomorrow's window (or today's last call minute). A restart before it
	// must keep that exact nextAt instead of re-drawing a new moment.
	statePath := filepath.Join(t.TempDir(), "pet-calls.json")
	clock := newBubbleFakeClock(time.Date(2026, 12, 28, 10, 0, 0, 0, loc))
	fired := 0
	newSched := func() *petCallScheduler {
		return newPetCallScheduler(petCallOptions{
			StatePath: statePath,
			Config:    enabledCallMeConfig(),
			Fire:      func(petCallNotice) error { fired++; return nil },
			Now:       clock.Now,
			After:     clock.After,
			IntN:      func(int) int { return 0 },
		})
	}
	s1 := newSched()
	s1.Start()
	s1.mu.Lock()
	first := s1.state.NextAt
	s1.mu.Unlock()
	clock.Advance(2 * time.Hour)
	if fired != 1 {
		t.Fatalf("expected the 10:00 call to fire, got %d", fired)
	}
	nextAfter := s1.Snapshot().NextAt
	if nextAfter == "" || nextAfter == first {
		t.Fatalf("nextAt must advance after the call: %q -> %q", first, nextAfter)
	}
	s1.Close()

	clock.Advance(30 * time.Minute) // restart later, before nextAt
	s2 := newSched()
	s2.Start()
	if got := s2.Snapshot().NextAt; got != nextAfter {
		t.Fatalf("restart changed nextAt: %q -> %q (want the same)", nextAfter, got)
	}
	if fired != 1 {
		t.Fatalf("restart must not fire again today, fired=%d", fired)
	}
}

func TestResolveNotificationPressCallMeTargetsStage(t *testing.T) {
	act := resolveNotificationPress(petCallNotificationID, nil)
	if !act.Handled || !act.CallMe || act.Path != "/" {
		t.Fatalf("amadeus:callme press = %+v, want handled → stage / with CallMe", act)
	}
	if act.ReminderID != "" || act.ReminderBody != "" {
		t.Fatalf("call press must not look like a reminder: %+v", act)
	}
	// Existing reminder routes are unchanged.
	if r := resolveNotificationPress("amadeus:reminder:rem-1", nil); !r.Handled || r.CallMe || r.Path != "/reminders" {
		t.Fatalf("reminder fallback changed: %+v", r)
	}
	if o := resolveNotificationPress("amadeus:notify", nil); o.Handled {
		t.Fatalf("unrelated notification must stay ignored: %+v", o)
	}

	// reminderBubbleHost records the call notice copy (title/body) on Notify.
	hub := newStageStateHub(nil)
	authorizeTestQuotes(t, hub)
	inner := &stubReminderNotifyHost{onNotify: func(system.Notification) error { return nil }}
	bh := newReminderBubbleHost(inner, hub)
	if err := bh.Notify(system.Notification{
		ID:    petCallNotificationID,
		Title: "牧濑红莉栖",
		Body:  "喂？方便说两句吗。",
	}); err != nil {
		t.Fatal(err)
	}
	title, body, ok := bh.Call()
	if !ok || title != "牧濑红莉栖" || body != "喂？方便说两句吗。" {
		t.Fatalf("Call() = (%q, %q, %v)", title, body, ok)
	}
	if got := hub.Snapshot().ReminderText; got == "" {
		t.Fatal("delivered call should surface on the stage hub")
	}
}

func TestDeliverPetCallNotificationAndPressOpensStage(t *testing.T) {
	var mu sync.Mutex
	var hub *StageStateHub
	var emitted []map[string]any
	var navigate []string
	var shownWindow int
	var cxRef *core.Scope
	ready := make(chan *core.Scope, 1)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		mu.Lock()
		hub = newStageStateHub(cx)
		authorizeTestQuotes(t, hub)
		emit := func(ev string, data any) {
			cp := map[string]any{"event": ev}
			if m, ok := data.(map[string]any); ok {
				for k, v := range m {
					cp[k] = v
				}
			}
			mu.Lock()
			emitted = append(emitted, cp)
			mu.Unlock()
		}
		showWindow := func() { mu.Lock(); shownWindow++; mu.Unlock() }
		navigateTo := func(p string) { mu.Lock(); navigate = append(navigate, p); mu.Unlock() }
		cxRef = cx
		// Same branch as app.go's OnNotificationPress.
		cx.OnNotificationPress(func(id string) {
			act := resolveNotificationPress(id, nil)
			if !act.Handled {
				return
			}
			showWindow()
			if act.CallMe {
				title, body := defaultPetCallNotice("")
				text := hub.SetReminderBubble(title, body)
				emit(petCallEvent, map[string]any{"title": title, "body": body, "text": text})
			}
			navigateTo(act.Path)
		})
		mu.Unlock()
		select {
		case ready <- cx:
		default:
		}
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSLinux}), nsgotest.Size(400, 300))
	<-ready
	app.NotificationPermission = core.NotificationsGranted
	petCallDeliverMu.Lock()
	petCallLastDeliver = time.Time{}
	petCallDeliverMu.Unlock()

	// The call scheduler runs on its own goroutine (timer) — deliver there.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		mu.Lock()
		cx := cxRef
		h := hub
		mu.Unlock()
		_ = deliverPetCall(cx, h, func(ev string, data any) {
			cp := map[string]any{"event": ev}
			if m, ok := data.(map[string]any); ok {
				for k, v := range m {
					cp[k] = v
				}
			}
			mu.Lock()
			emitted = append(emitted, cp)
			mu.Unlock()
		}, petCallNotice{Title: "牧濑红莉栖", Body: "喂？方便说两句吗。"})
	}()
	wg.Wait()
	for range 100 {
		app.Advance(20 * time.Millisecond)
		if len(app.Notifications) > 0 {
			break
		}
	}
	app.Settle()

	if len(app.Notifications) != 1 {
		t.Fatalf("expected 1 system notification, got %+v", app.Notifications)
	}
	n := app.Notifications[0]
	if n.ID != petCallNotificationID {
		t.Fatalf("call notification ID = %q, want %q", n.ID, petCallNotificationID)
	}
	if n.Title != "牧濑红莉栖" || n.Body != "喂？方便说两句吗。" {
		t.Fatalf("call notification copy = (%q, %q)", n.Title, n.Body)
	}
	mu.Lock()
	if x := hub.Snapshot().ReminderText; x != "喂？方便说两句吗。" {
		mu.Unlock()
		t.Fatalf("pet bubble should carry the call line, got %q", x)
	}
	mu.Unlock()

	// Pressing the notification calls showWindow + navigates to the stage.
	app.PressNotification(petCallNotificationID)
	app.Settle()
	mu.Lock()
	defer mu.Unlock()
	if shownWindow != 1 {
		t.Fatalf("showWindow called %d times, want 1", shownWindow)
	}
	if len(navigate) != 1 || navigate[0] != "/" {
		t.Fatalf("navigate = %v, want [/]", navigate)
	}
	foundCard := false
	for _, ev := range emitted {
		if ev["event"] == petCallEvent {
			foundCard = true
		}
	}
	if !foundCard {
		t.Fatalf("expected %s event, got %+v", petCallEvent, emitted)
	}
}

func TestDeliverPetCallReasonRespectsRedaction(t *testing.T) {
	var emitted []map[string]any
	var hub *StageStateHub
	var rootCx *core.Scope
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		rootCx = cx
		hub = newStageStateHub(cx)
		return core.View{}
	})
	emit := func(ev string, data any) {
		if m, ok := data.(map[string]any); ok {
			cp := map[string]any{"event": ev}
			for k, v := range m {
				cp[k] = v
			}
			emitted = append(emitted, cp)
		}
	}
	// 1. 未脱敏：可选 Reason 随 pet.callNotice 透传。
	petCallDeliverMu.Lock()
	petCallLastDeliver = time.Time{}
	petCallDeliverMu.Unlock()
	app.Post(func() {
		hub.syncQuote(QuoteProjection{Subject: "sub-1", Redacted: false, Kind: "bind", Revision: 1, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
		_ = deliverPetCallWithHostAndFront(rootCx, hub, nil, emit, petCallNotice{
			Title:  "牧濑红莉栖",
			Body:   "方便聊两句吗？",
			Reason: "想听听你的声音",
		}, func() bool { return true })
	})
	app.Advance(20 * time.Millisecond)
	if len(emitted) == 0 || emitted[len(emitted)-1]["reason"] != "想听听你的声音" {
		t.Fatalf("unredacted callNotice missing reason: %+v", emitted)
	}

	// 2. D15 脱敏开启（Redacted=true）：严禁在事件里附带 Reason。
	petCallDeliverMu.Lock()
	petCallLastDeliver = time.Time{}
	petCallDeliverMu.Unlock()
	emitted = nil
	app.Post(func() {
		redactedHub := newStageStateHub(rootCx)
		redactedHub.syncQuote(QuoteProjection{Subject: "sub-2", Redacted: true, Kind: "bind", Revision: 1, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
		_ = deliverPetCallWithHostAndFront(rootCx, redactedHub, nil, emit, petCallNotice{
			Title:  "牧濑红莉栖",
			Body:   "私密原话",
			Reason: "绝不能泄露的理由",
		}, func() bool { return true })
	})
	app.Advance(20 * time.Millisecond)
	if len(emitted) == 0 {
		t.Fatal("expected redacted callNotice event to be emitted")
	}
	last := emitted[len(emitted)-1]
	if _, hasReason := last["reason"]; hasReason {
		t.Fatalf("redacted callNotice must not leak reason: %+v", last)
	}
	if last["body"] != "有一通来电" {
		t.Fatalf("redacted callNotice body = %v, want 有一通来电", last["body"])
	}
}
