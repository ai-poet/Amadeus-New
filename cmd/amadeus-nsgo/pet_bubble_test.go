package main

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

type bubbleFakeTimer struct {
	fireAt  time.Time
	fn      func()
	stopped bool
}

type bubbleFakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*bubbleFakeTimer
}

func newBubbleFakeClock(t time.Time) *bubbleFakeClock {
	return &bubbleFakeClock{now: t}
}

func (c *bubbleFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *bubbleFakeClock) After(d time.Duration, fn func()) func() {
	c.mu.Lock()
	tm := &bubbleFakeTimer{fireAt: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, tm)
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		tm.stopped = true
		c.mu.Unlock()
	}
}

// SetNow moves the clock to t (firing timers due at or before t) without
// necessarily waiting for intermediate minutes.
func (c *bubbleFakeClock) SetNow(t time.Time) time.Time {
	c.mu.Lock()
	d := t.Sub(c.now)
	c.mu.Unlock()
	if d < 0 {
		d = 0
	}
	c.Advance(d)
	return c.Now()
}

func (c *bubbleFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()

	for {
		c.mu.Lock()
		var next *bubbleFakeTimer
		for _, tm := range c.timers {
			if tm.stopped || tm.fireAt.After(target) {
				continue
			}
			if next == nil || tm.fireAt.Before(next.fireAt) {
				next = tm
			}
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		next.stopped = true
		if next.fireAt.After(c.now) {
			c.now = next.fireAt
		}
		fn := next.fn
		c.mu.Unlock()
		fn()
	}
}

func TestPetBubbleSlotAndBuiltinQuoteConstraints(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cases := []struct {
		hour, min int
		want      petBubbleSlot
	}{
		{7, 0, petSlotMorning},
		{8, 59, petSlotMorning},
		{9, 0, petSlotDay},
		{11, 59, petSlotDay},
		{12, 0, petSlotNoon},
		{12, 59, petSlotNoon},
		{13, 0, petSlotDay},
		{22, 59, petSlotDay},
		{23, 0, petSlotLate},
		{23, 59, petSlotLate},
		{0, 0, petSlotLate},
		{0, 10, petSlotLate},
		{1, 59, petSlotLate},
		{2, 0, petSlotDay},
		{6, 59, petSlotDay},
	}
	for _, tc := range cases {
		ts := time.Date(2026, 12, 27, tc.hour, tc.min, 0, 0, loc)
		if got := petBubbleSlotAt(ts); got != tc.want {
			t.Errorf("petBubbleSlotAt(%02d:%02d) = %q, want %q", tc.hour, tc.min, got, tc.want)
		}
	}

	// Verify built-in quote table has 3-5 Kurisu lines per slot, each <= 40 runes.
	for _, slot := range []petBubbleSlot{petSlotMorning, petSlotNoon, petSlotLate, petSlotDay} {
		lines := builtinPetBubbleQuotes[slot]
		if len(lines) < 3 || len(lines) > 5 {
			t.Fatalf("slot %q has %d lines, want 3..5", slot, len(lines))
		}
		for i, line := range lines {
			n := utf8.RuneCountInString(line)
			if n == 0 || n > 40 {
				t.Errorf("slot %q line %d has %d runes (must be 1..40): %q", slot, i, n, line)
			}
		}
	}
}

func TestPetBubbleQuietHours(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 27, h, m, 0, 0, loc) }

	// Default quiet hours 00:00-07:00: 23:00-23:59 allowed, 00:00-06:59 quiet, 07:00 allowed.
	for _, tc := range []struct {
		h, m int
		want bool
	}{
		{23, 0, false},
		{23, 59, false},
		{0, 0, true},
		{0, 10, true},
		{1, 59, true},
		{6, 59, true},
		{7, 0, false},
		{12, 30, false},
	} {
		if got := isInQuietHours(at(tc.h, tc.m), "00:00-07:00"); got != tc.want {
			t.Errorf("isInQuietHours(%02d:%02d, 00:00-07:00) = %v, want %v", tc.h, tc.m, got, tc.want)
		}
	}

	// Cross-midnight quiet hours 23:00-07:00.
	if !isInQuietHours(at(23, 30), "23:00-07:00") || !isInQuietHours(at(2, 0), "23:00-07:00") {
		t.Fatal("23:30 and 02:00 must be inside 23:00-07:00")
	}
	if isInQuietHours(at(22, 59), "23:00-07:00") || isInQuietHours(at(7, 0), "23:00-07:00") {
		t.Fatal("22:59 and 07:00 must be outside 23:00-07:00")
	}

	// Disabled quiet hours 00:00-00:00.
	if isInQuietHours(at(0, 10), "00:00-00:00") {
		t.Fatal("00:00-00:00 must disable quiet hours")
	}

	// End-to-end: starting at 00:10 with default quiet hours skips until 07:00.
	clock := newBubbleFakeClock(time.Date(2026, 12, 27, 0, 10, 0, 0, loc))
	var shown []string
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles.json"),
		Config:    func() config.PetBubblesConfig { return config.DefaultSystemCapabilities().Fun.PetBubbles },
		Show:      func(text, _ string, _ time.Duration) { shown = append(shown, text) },
		Now:       clock.Now,
		After:     clock.After,
		IntN:      func(int) int { return 0 },
	})
	defer sched.Close()
	sched.Start()

	clock.Advance(6*time.Hour + 49*time.Minute) // 06:59
	if len(shown) != 0 {
		t.Fatalf("expected 0 bubbles during quiet hours, got %+v", shown)
	}
	clock.Advance(time.Minute) // 07:00 -> morning fires
	if len(shown) != 1 {
		t.Fatalf("expected morning bubble at 07:00, got %+v", shown)
	}

	// At 23:30 (outside 00:00-07:00), late slot CAN fire.
	clockLate := newBubbleFakeClock(time.Date(2026, 12, 27, 23, 30, 0, 0, loc))
	var shownLate []string
	schedLate := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles-late.json"),
		Config:    func() config.PetBubblesConfig { return config.DefaultSystemCapabilities().Fun.PetBubbles },
		Show:      func(text, _ string, _ time.Duration) { shownLate = append(shownLate, text) },
		Now:       clockLate.Now,
		After:     clockLate.After,
		IntN:      func(int) int { return 0 },
	})
	defer schedLate.Close()
	schedLate.Start()
	clockLate.Advance(time.Second)
	if len(shownLate) != 1 {
		t.Fatalf("expected late bubble at 23:30 (outside 00:00-07:00), got %+v", shownLate)
	}
}

func TestPetBubbleLateCrossMidnightLastFiredNoDuplicate(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// Verify date key attribution: 2026-12-28 00:10 belongs to 2026-12-27 (start day of 23:00 late slot).
	tBefore := time.Date(2026, 12, 27, 23, 30, 0, 0, loc)
	tAfter := time.Date(2026, 12, 28, 0, 10, 0, 0, loc)
	if got := petBubbleSlotDateKey(petSlotLate, tBefore); got != "2026-12-27" {
		t.Fatalf("23:30 late date key = %q, want 2026-12-27", got)
	}
	if got := petBubbleSlotDateKey(petSlotLate, tAfter); got != "2026-12-27" {
		t.Fatalf("00:10 late date key = %q, want 2026-12-27", got)
	}

	// With quiet hours 02:00-07:00 (so 00:10 is NOT silenced by quiet hours),
	// firing at 23:30 on Dec 27 must prevent firing again at 00:10 on Dec 28 even across restart.
	statePath := filepath.Join(t.TempDir(), "pet-bubbles.json")
	cfg := config.DefaultSystemCapabilities().Fun.PetBubbles
	cfg.QuietHours = "02:00-07:00"

	clock1 := newBubbleFakeClock(tBefore)
	var shown1 []string
	s1 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Show:      func(text, _ string, _ time.Duration) { shown1 = append(shown1, text) },
		Now:       clock1.Now,
		After:     clock1.After,
		IntN:      func(int) int { return 0 },
	})
	s1.Start()
	clock1.Advance(time.Second)
	s1.Close()
	if len(shown1) != 1 {
		t.Fatalf("expected 1 late bubble at 23:30, got %+v", shown1)
	}
	if got := s1.Snapshot().LastFired["late"]; got != "2026-12-27" {
		t.Fatalf("lastFired.late = %q, want 2026-12-27", got)
	}

	// Simulate restart at 2026-12-28 00:10 -> must NOT re-fire late for 2026-12-27.
	clock2 := newBubbleFakeClock(tAfter)
	var shown2 []string
	s2 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Show:      func(text, _ string, _ time.Duration) { shown2 = append(shown2, text) },
		Now:       clock2.Now,
		After:     clock2.After,
		IntN:      func(int) int { return 0 },
	})
	defer s2.Close()
	s2.Start()
	clock2.Advance(110 * time.Minute) // advance through 02:00
	if len(shown2) != 0 {
		t.Fatalf("00:10..02:00 must not duplicate 23:30 late bubble, got %+v", shown2)
	}

	// Next night at 2026-12-28 23:05 -> new slot date 2026-12-28 CAN fire once.
	clock3 := newBubbleFakeClock(time.Date(2026, 12, 28, 23, 5, 0, 0, loc))
	var shown3 []string
	s3 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Show:      func(text, _ string, _ time.Duration) { shown3 = append(shown3, text) },
		Now:       clock3.Now,
		After:     clock3.After,
		IntN:      func(int) int { return 0 },
	})
	defer s3.Close()
	s3.Start()
	clock3.Advance(time.Second)
	if len(shown3) != 1 || s3.Snapshot().LastFired["late"] != "2026-12-28" {
		t.Fatalf("next night late bubble failed: shown=%+v lastFired=%+v", shown3, s3.Snapshot().LastFired)
	}
}

func TestPetBubbleSkipsWhenBusyAndReschedules30Min(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	clock := newBubbleFakeClock(time.Date(2026, 12, 27, 12, 0, 0, 0, loc))
	var busy atomic.Bool
	busy.Store(true)
	var shown []string

	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles.json"),
		Config:    func() config.PetBubblesConfig { return config.DefaultSystemCapabilities().Fun.PetBubbles },
		Busy:      busy.Load,
		Show:      func(text, _ string, _ time.Duration) { shown = append(shown, text) },
		Now:       clock.Now,
		After:     clock.After,
		IntN:      func(int) int { return 0 },
	})
	defer sched.Close()
	sched.Start()

	// At 12:00 busy -> skipped, rescheduled to 12:30.
	clock.Advance(time.Second)
	if len(shown) != 0 {
		t.Fatalf("must not emit while in call/speaking, got %+v", shown)
	}
	wantNext := time.Date(2026, 12, 27, 12, 30, 0, 0, loc).Format(time.RFC3339)
	if got := sched.Snapshot().NextAt; got != wantNext {
		t.Fatalf("rescheduled NextAt = %q, want %q", got, wantNext)
	}

	// End call and advance 29m58s -> still not fired.
	busy.Store(false)
	clock.Advance(29*time.Minute + 58*time.Second)
	if len(shown) != 0 {
		t.Fatalf("fired before 30m retry delay: %+v", shown)
	}
	// Advance remaining 2s to 12:30 -> noon fires cleanly.
	clock.Advance(2 * time.Second)
	if len(shown) != 1 {
		t.Fatalf("expected noon bubble at 12:30 after call ended, got %+v", shown)
	}
	if got := sched.Snapshot().LastFired["noon"]; got != "2026-12-27" {
		t.Fatalf("lastFired.noon = %q, want 2026-12-27", got)
	}
}

func TestPickPetBubbleQuoteNeverRepeatsConsecutively(t *testing.T) {
	for _, slot := range []petBubbleSlot{petSlotMorning, petSlotNoon, petSlotLate, petSlotDay} {
		// Even with a deterministic RNG returning 0 every time, consecutive
		// picks must never repeat the immediately preceding sentence.
		last := ""
		seen := make(map[string]bool)
		for i := range 20 {
			got := pickPetBubbleQuote(slot, last, func(int) int { return 0 })
			if got == "" {
				t.Fatalf("slot %q iteration %d returned empty quote", slot, i)
			}
			if got == last {
				t.Fatalf("slot %q repeated quote %q consecutively", slot, got)
			}
			seen[got] = true
			last = got
		}
		if len(seen) < 2 {
			t.Fatalf("slot %q only produced %d distinct quotes", slot, len(seen))
		}
	}
}

func TestPetBubbleDisabledAndMaxPerDay(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	clock := newBubbleFakeClock(time.Date(2026, 12, 27, 7, 0, 0, 0, loc))

	var mu sync.Mutex
	cfg := config.DefaultSystemCapabilities().Fun.PetBubbles
	cfg.Enabled = false
	cfg.MaxPerDay = 2
	cfg.IntervalMinMinutes = 120
	cfg.IntervalMaxMinutes = 120

	var shown []string
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles.json"),
		Config: func() config.PetBubblesConfig {
			mu.Lock()
			defer mu.Unlock()
			return cfg
		},
		Show:  func(text, _ string, _ time.Duration) { shown = append(shown, text) },
		Now:   clock.Now,
		After: clock.After,
		IntN:  func(int) int { return 0 },
	})
	defer sched.Close()
	sched.Start()

	clock.Advance(4 * time.Hour)
	if len(shown) != 0 {
		t.Fatalf("disabled scheduler must emit 0 bubbles, got %+v", shown)
	}

	// Enable live via ReloadConfig -> fires up to MaxPerDay=2 across the rest of the day.
	mu.Lock()
	cfg.Enabled = true
	mu.Unlock()
	sched.ReloadConfig()

	clock.Advance(12 * time.Hour)
	if len(shown) != 2 {
		t.Fatalf("expected MaxPerDay=2 bubbles, got %d (%+v)", len(shown), shown)
	}
}

type bubbleFire struct {
	at   time.Time
	slot petBubbleSlot
}

// bubbleTestLine maps every built-in quote back to the slot it belongs to, so
// tests can tell which slot an emitted line came from.
var bubbleTestLine = map[string]petBubbleSlot{}

func init() {
	for slot, lines := range builtinPetBubbleQuotes {
		for _, line := range lines {
			bubbleTestLine[line] = slot
		}
	}
}

// bubbleTestClock is a fake timer source that also remembers the fake-clock
// time when each timer actually fired, so a bubble can be recorded at the
// exact time of the timer callback that emitted it (the fake clock advances in
// whole-second steps, which can carry the timer past its due time).
type bubbleTestClock struct {
	clock    *bubbleFakeClock
	lastFire time.Time
	arms     int
	nextAt   []string // State.NextAt at every arm (read while the scheduler lock is held)
	state    func() string
}

func newBubbleTestClock(start time.Time) *bubbleTestClock {
	return &bubbleTestClock{clock: newBubbleFakeClock(start)}
}

func (c *bubbleTestClock) Now() time.Time { return c.clock.Now() }

func (c *bubbleTestClock) After(d time.Duration, fn func()) func() {
	c.arms++
	if c.state != nil {
		c.nextAt = append(c.nextAt, c.state())
	}
	return c.clock.After(d, func() {
		c.lastFire = c.clock.Now()
		fn()
	})
}

// runBubbleClock starts a scheduler on start and advances the fake clock one
// second at a time until until, recording every emitted bubble at the fake
// clock time of the timer callback that emitted it.
func runBubbleClock(t *testing.T, statePath string, start time.Time, cfg config.PetBubblesConfig, intN func(int) int, until time.Time) (*petBubbleScheduler, []bubbleFire) {
	t.Helper()
	tc := newBubbleTestClock(start)
	var fires []bubbleFire
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Show: func(text, _ string, _ time.Duration) {
			fires = append(fires, bubbleFire{at: tc.lastFire, slot: bubbleTestLine[text]})
		},
		InitialDelay: 3 * time.Second,
		Now:          tc.Now,
		After:        tc.After,
		IntN:         intN,
	})
	sched.Start()
	for tc.Now().Before(until) {
		tc.clock.Advance(time.Second)
	}
	return sched, fires
}

// bubbleStateAt loads a persisted state file and snapshots it as if the clock
// read at.
func bubbleStateAt(t *testing.T, statePath string, at time.Time, cfg config.PetBubblesConfig) petBubbleRuntimeStatus {
	t.Helper()
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Now:       func() time.Time { return at },
		After:     func(time.Duration, func()) func() { return func() {} },
	})
	if err := sched.Load(); err != nil {
		t.Fatalf("load state: %v", err)
	}
	defer sched.Close()
	return sched.Snapshot()
}

func bubbleFiresString(fires []bubbleFire) string {
	out := ""
	for _, f := range fires {
		out += "\n  " + f.at.Format("01-02 15:04:05") + " " + string(f.slot)
	}
	return out
}

func quickBubbleConfig(quiet string) config.PetBubblesConfig {
	cfg := config.DefaultSystemCapabilities().Fun.PetBubbles
	cfg.QuietHours = quiet
	cfg.IntervalMinMinutes = 1
	cfg.IntervalMaxMinutes = 1
	return cfg
}

func TestPetBubbleDayKeyBubbleDayStartsAt0200(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, loc) }
	for _, tc := range []struct {
		when time.Time
		want string
	}{
		{at(27, 23, 59), "2026-12-27"},
		{at(28, 0, 0), "2026-12-27"},
		{at(28, 1, 59), "2026-12-27"},
		{at(28, 2, 0), "2026-12-28"},
		{at(28, 7, 0), "2026-12-28"},
		{at(28, 22, 0), "2026-12-28"},
	} {
		if got := petBubbleDayKey(tc.when); got != tc.want {
			t.Errorf("petBubbleDayKey(%s) = %q, want %q", tc.when.Format("01-02 15:04"), got, tc.want)
		}
		// The daily-counter key and the late-slot attribution key agree:
		// 00:00–01:59 belongs to the bubble day that started at 02:00 the
		// previous day, i.e. the same day as the 23:00 late window.
		if got := petBubbleSlotDateKey(petSlotLate, tc.when); got != tc.want {
			t.Errorf("petBubbleSlotDateKey(late, %s) = %q, want bubble day %q", tc.when.Format("01-02 15:04"), got, tc.want)
		}
	}
	for _, tc := range []struct {
		when time.Time
		want time.Time
	}{
		{at(28, 0, 30), at(28, 2, 0)},
		{at(28, 1, 59), at(28, 2, 0)},
		{at(28, 2, 0), at(29, 2, 0)},
		{at(28, 16, 0), at(29, 2, 0)},
		{at(28, 23, 0), at(29, 2, 0)},
	} {
		if got := nextBubbleDayStart(tc.when); !got.Equal(tc.want) {
			t.Errorf("nextBubbleDayStart(%s) = %s, want %s", tc.when.Format("01-02 15:04"), got.Format("01-02 15:04"), tc.want.Format("01-02 15:04"))
		}
	}
}

// TestPetBubbleNoMidnightTailWithoutQuietHours: with quiet hours disabled and
// a 1-minute interval, the 23:00 late bubble is NOT followed by another bubble
// at 00:00: 00:00–01:59 is a hard no-bubble window and the next wake is the
// 02:00 bubble-day boundary.
func TestPetBubbleNoMidnightTailWithoutQuietHours(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	statePath := filepath.Join(t.TempDir(), "pet-bubbles.json")
	cfg := quickBubbleConfig("00:00-00:00")
	until := time.Date(2026, 12, 29, 1, 59, 59, 0, loc)
	sched, fires := runBubbleClock(t, statePath, time.Date(2026, 12, 28, 23, 0, 0, 0, loc), cfg, func(n int) int { return 0 }, until)
	defer sched.Close()

	if len(fires) != 1 || fires[0].slot != petSlotLate || !fires[0].at.Equal(time.Date(2026, 12, 28, 23, 0, 3, 0, loc)) {
		t.Fatalf("expected only the 23:00:03 late bubble until 01:59:59, got%s", bubbleFiresString(fires))
	}
	// While parked in 00:00–01:59 the next wake sits on the bubble-day boundary.
	wantNext := time.Date(2026, 12, 29, 2, 0, 0, 0, loc).Format(time.RFC3339)
	if got := sched.Snapshot().NextAt; got != wantNext {
		t.Fatalf("nextAt at 01:59:59 = %q, want %q", got, wantNext)
	}
	// DayCount stays on the 12-28 bubble day through 00:00–01:59 (no reset at
	// midnight) and only rolls at the 02:00 boundary.
	for _, tc := range []struct {
		when time.Time
		want int
	}{
		{time.Date(2026, 12, 29, 0, 0, 0, 0, loc), 1},
		{time.Date(2026, 12, 29, 0, 30, 0, 0, loc), 1},
		{time.Date(2026, 12, 29, 1, 59, 0, 0, loc), 1},
		{time.Date(2026, 12, 29, 2, 0, 0, 0, loc), 0},
	} {
		if st := bubbleStateAt(t, statePath, tc.when, cfg); st.FiredToday != tc.want {
			t.Fatalf("firedToday at %s = %d, want %d", tc.when.Format("01-02 15:04"), st.FiredToday, tc.want)
		}
	}

	// Restart at 01:58: the scheduler still parks on 02:00 and the first
	// bubble of the new bubble day lands just after the boundary.
	tc := newBubbleTestClock(time.Date(2026, 12, 29, 1, 58, 0, 0, loc))
	var later []bubbleFire
	sched2 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Show: func(text, _ string, _ time.Duration) {
			later = append(later, bubbleFire{at: tc.lastFire, slot: bubbleTestLine[text]})
		},
		InitialDelay: 3 * time.Second,
		Now:          tc.Now,
		After:        tc.After,
		IntN:         func(n int) int { return 0 },
	})
	defer sched2.Close()
	sched2.Start()
	if got := sched2.Snapshot().NextAt; got != wantNext {
		t.Fatalf("restart at 01:58: nextAt = %q, want %q (parked on the 02:00 boundary)", got, wantNext)
	}
	for tc.Now().Before(time.Date(2026, 12, 29, 2, 0, 2, 0, loc)) {
		tc.clock.Advance(time.Second)
	}
	if len(later) != 1 || later[0].slot != petSlotDay || !later[0].at.Equal(time.Date(2026, 12, 29, 2, 0, 0, 0, loc)) {
		t.Fatalf("expected one day bubble at the 02:00 bubble-day start, got%s", bubbleFiresString(later))
	}
	if got := sched2.Snapshot().FiredToday; got != 1 {
		t.Fatalf("firedToday after the 02:00 bubble = %d, want 1 (DayCount rolled at 02:00)", got)
	}
}

// TestPetBubbleNoEarlyMorningFireOnStartup: starting at 00:10 with quiet hours
// disabled must not fire the late slot; the first wake is the 02:00 boundary.
func TestPetBubbleNoEarlyMorningFireOnStartup(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	clock := newBubbleFakeClock(time.Date(2026, 12, 28, 0, 10, 0, 0, loc))
	var shown []string
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles.json"),
		Config:    func() config.PetBubblesConfig { return quickBubbleConfig("00:00-00:00") },
		Show:      func(text, _ string, _ time.Duration) { shown = append(shown, text) },
		Now:       clock.Now,
		After:     clock.After,
		IntN:      func(int) int { return 0 },
	})
	defer sched.Close()
	sched.Start()
	wantNext := time.Date(2026, 12, 28, 2, 0, 0, 0, loc).Format(time.RFC3339)
	if got := sched.Snapshot().NextAt; got != wantNext {
		t.Fatalf("startup at 00:10 with quiet disabled: nextAt = %q, want %q", got, wantNext)
	}
	clock.Advance(109*time.Minute + 59*time.Second) // 01:59:59
	if len(shown) != 0 {
		t.Fatalf("00:00–01:59 must never fire, got %+v", shown)
	}
	if got := sched.Snapshot().LastFired["late"]; got != "" {
		t.Fatalf("late must not be marked fired in 00:00–01:59, lastFired.late = %q", got)
	}
	if got := sched.Snapshot().NextAt; got != wantNext {
		t.Fatalf("nextAt at 01:59:59 = %q, want %q", got, wantNext)
	}
}

// TestPetBubbleNoQuietLateThenNextBubbleNotAtMidnight: quiet disabled,
// MaxPerDay=2, 1-minute interval: 23:00:03 late, then the next bubble at the
// 02:00 bubble-day start (never 00:00), which is the 2nd bubble of the new
// bubble day.
func TestPetBubbleNoQuietLateThenNextBubbleNotAtMidnight(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := quickBubbleConfig("00:00-00:00")
	cfg.MaxPerDay = 2
	sched, fires := runBubbleClock(t, filepath.Join(t.TempDir(), "pet-bubbles.json"), time.Date(2026, 12, 28, 23, 0, 0, 0, loc), cfg, func(n int) int { return 0 }, time.Date(2026, 12, 29, 2, 0, 1, 0, loc))
	defer sched.Close()
	if len(fires) != 2 {
		t.Fatalf("expected 2 bubbles (23:00 late + 02:00 day), got%s", bubbleFiresString(fires))
	}
	if fires[0].slot != petSlotLate || !fires[0].at.Equal(time.Date(2026, 12, 28, 23, 0, 3, 0, loc)) {
		t.Fatalf("first bubble = %s %s, want late at 23:00:03", fires[0].at.Format("01-02 15:04:05"), fires[0].slot)
	}
	if fires[1].slot != petSlotDay || !fires[1].at.Equal(time.Date(2026, 12, 29, 2, 0, 0, 0, loc)) {
		t.Fatalf("second bubble = %s %s, want day at the 02:00:00 bubble-day boundary", fires[1].at.Format("01-02 15:04:05"), fires[1].slot)
	}
}

// TestPetBubbleQuiet2300SkipsLateSlot: quiet=23:00-07:00 — the 23:00–23:59
// late firing window is covered, so that night's late slot is skipped (never
// deferred to 07:00, never marked fired), 00:00–01:59 stays silent, and the
// next bubble is the 07:00 morning window.
func TestPetBubbleQuiet2300SkipsLateSlot(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := quickBubbleConfig("23:00-07:00")
	wantSeven := time.Date(2026, 12, 29, 7, 0, 0, 0, loc).Format(time.RFC3339)

	// 22:30: the 23:00 late window is quiet-covered -> no late candidate.
	// (The regular 1-minute candidate at 22:31 is not affected by the late
	// slot; what matters is that no fixed window is left at 23:00/00:00/02:00.)
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles.json"),
		Config:    func() config.PetBubblesConfig { return cfg },
		Now:       func() time.Time { return time.Date(2026, 12, 28, 22, 30, 0, 0, loc) },
		After:     func(time.Duration, func()) func() { return func() {} },
	})
	defer sched.Close()
	if got := sched.nextUnfiredFixedWindowStartLocked(time.Date(2026, 12, 28, 22, 30, 0, 0, loc), cfg); !got.Equal(time.Date(2026, 12, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("nextUnfiredFixedWindowStartLocked(22:30, quiet 23:00-07:00) = %s, want 12-29 07:00 (late skipped)", got.Format("01-02 15:04"))
	}
	if got := sched.computeNextWakeLocked(time.Date(2026, 12, 28, 22, 59, 30, 0, loc), cfg); !got.Equal(time.Date(2026, 12, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("computeNextWakeLocked(22:59:30) = %s, want %q (quiet end, not 23:00 late)", got.Format("01-02 15:04:05"), wantSeven)
	}
	// 23:00 exactly: the timer path skips the late slot and postpones to the
	// end of quiet hours.
	if got := sched.clampCandidateLocked(time.Date(2026, 12, 28, 23, 0, 0, 0, loc), cfg); !got.Equal(time.Date(2026, 12, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("clampCandidateLocked(23:00, quiet 23:00-07:00) = %s, want 12-29 07:00", got.Format("01-02 15:04"))
	}
	// 23:30 (inside quiet, already past the 23:00 start): same, no late re-arm.
	if got := sched.computeNextWakeLocked(time.Date(2026, 12, 28, 23, 30, 0, 0, loc), cfg); !got.Equal(time.Date(2026, 12, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("computeNextWakeLocked(23:30) = %s, want 12-29 07:00", got.Format("01-02 15:04"))
	}

	// End to end from 23:00: nothing during the night, morning fires at 07:00,
	// lastFired.late stays empty.
	tc := newBubbleTestClock(time.Date(2026, 12, 28, 23, 0, 0, 0, loc))
	var fires []bubbleFire
	sched2 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles-night.json"),
		Config:    func() config.PetBubblesConfig { return cfg },
		Show: func(text, _ string, _ time.Duration) {
			fires = append(fires, bubbleFire{at: tc.lastFire, slot: bubbleTestLine[text]})
		},
		Now:   tc.Now,
		After: tc.After,
		IntN:  func(int) int { return 0 },
	})
	defer sched2.Close()
	sched2.Start()
	if got := sched2.Snapshot().NextAt; got != wantSeven {
		t.Fatalf("start at 23:00 with quiet 23:00-07:00: nextAt = %q, want %q", got, wantSeven)
	}
	for tc.Now().Before(time.Date(2026, 12, 29, 7, 0, 2, 0, loc)) {
		tc.clock.Advance(time.Second)
	}
	if len(fires) != 1 || fires[0].slot != petSlotMorning || !fires[0].at.Equal(time.Date(2026, 12, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("expected only the 07:00 morning bubble after the quiet night, got%s", bubbleFiresString(fires))
	}
	if got := sched2.Snapshot().LastFired["late"]; got != "" {
		t.Fatalf("lastFired.late must stay empty for the skipped late slot, got %q", got)
	}

	// A late slot abandoned by quiet hours is never re-fired later that night
	// even when quiet ends at 23:30: 23:30 is a regular candidate, not the
	// late fixed slot.
	cfgLateQuiet := quickBubbleConfig("23:00-23:30")
	tc2 := newBubbleTestClock(time.Date(2026, 12, 28, 23, 0, 0, 0, loc))
	var evening []bubbleFire
	sched3 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles-late-quiet.json"),
		Config:    func() config.PetBubblesConfig { return cfgLateQuiet },
		Show: func(text, _ string, _ time.Duration) {
			evening = append(evening, bubbleFire{at: tc2.lastFire, slot: bubbleTestLine[text]})
		},
		Now:   tc2.Now,
		After: tc2.After,
		IntN:  func(int) int { return 0 },
	})
	defer sched3.Close()
	sched3.Start()
	for tc2.Now().Before(time.Date(2026, 12, 29, 0, 0, 0, 0, loc)) {
		tc2.clock.Advance(time.Second)
	}
	// 23:30 is a regular (non-forced) candidate right after quiet ends, and
	// petBubbleSlotAt(23:30) calls the hour "late", so that regular bubble is
	// labelled late and marks lastFired.late — but it is NOT the forced late
	// window deferred past quiet: the first bubble is at 23:30:00, not at 23:00
	// and not a "skipped then re-armed" late window.
	if len(evening) != 1 || !evening[0].at.Equal(time.Date(2026, 12, 28, 23, 30, 0, 0, loc)) {
		t.Fatalf("expected a single regular bubble at 23:30 right after quiet ends, got%s", bubbleFiresString(evening))
	}
	if got := sched3.Snapshot().FiredToday; got != 1 {
		t.Fatalf("firedToday after the single 23:30 bubble = %d, want 1 (no extra forced late bubble)", got)
	}
}

// TestPetBubbleDayCountPerBubbleDayAcrossMidnight: MaxPerDay is counted per
// bubble day (02:00–next 01:59). With quiet disabled and a 1-minute interval,
// 5 day bubbles (16:01–16:05), then the 23:00 late bubble as the 6th, then the
// cap parks the scheduler on 12-29 02:00: nothing fires in 00:00–01:59, and
// the DayCount roll at 02:00 lets the new bubble day fire again.
func TestPetBubbleDayCountPerBubbleDayAcrossMidnight(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := quickBubbleConfig("00:00-00:00")
	cfg.MaxPerDay = 6
	statePath := filepath.Join(t.TempDir(), "pet-bubbles.json")
	tc := newBubbleTestClock(time.Date(2026, 12, 28, 16, 0, 0, 0, loc))
	var fires []bubbleFire
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath:    statePath,
		Config:       func() config.PetBubblesConfig { return cfg },
		Show:         func(string, string, time.Duration) {},
		InitialDelay: 3 * time.Second,
		Now:          tc.Now,
		After:        tc.After,
		IntN:         func(int) int { return 0 },
	})
	defer sched.Close()
	// After is always called from armAtLocked while the scheduler lock is held,
	// so reading state.NextAt there is race-free (showFn, by contrast, runs
	// after the lock is released).
	tc.state = func() string { return sched.state.NextAt }
	sched.showFn = func(text, _ string, _ time.Duration) {
		fires = append(fires, bubbleFire{at: tc.lastFire, slot: bubbleTestLine[text]})
	}
	sched.Start()

	stepTo := func(t time.Time) {
		for tc.Now().Before(t) {
			tc.clock.Advance(time.Second)
		}
	}
	stepTo(time.Date(2026, 12, 28, 16, 5, 59, 0, loc))
	if len(fires) != 5 {
		t.Fatalf("16:00–16:05:59: expected 5 day bubbles (16:01..16:05), got%s", bubbleFiresString(fires))
	}
	for i, f := range fires {
		if f.slot != petSlotDay || !f.at.Equal(time.Date(2026, 12, 28, 16, i+1, 0, 0, loc)) {
			t.Fatalf("bubble %d = %s %s, want day at 16:%02d:00", i, f.at.Format("01-02 15:04:05"), f.slot, i+1)
		}
	}
	// The latest arm is the one made right after the 5th bubble: the next
	// regular candidate at 16:06.
	if got, want := tc.nextAt[len(tc.nextAt)-1], time.Date(2026, 12, 28, 16, 6, 0, 0, loc).Format(time.RFC3339); got != want {
		t.Fatalf("after the 5th bubble: nextAt = %q, want %q", got, want)
	}

	// The 6th bubble is the regular 16:06 candidate, not the 23:00 late window:
	// the random interval (16:05 + 1m) is earlier than the late window.
	stepTo(time.Date(2026, 12, 28, 23, 2, 0, 0, loc))
	if len(fires) != 6 || fires[5].slot != petSlotDay || !fires[5].at.Equal(time.Date(2026, 12, 28, 16, 6, 0, 0, loc)) {
		t.Fatalf("expected the 16:06 day bubble as the 6th (cap reached before 23:00), got%s", bubbleFiresString(fires))
	}
	if got, want := tc.nextAt[len(tc.nextAt)-1], time.Date(2026, 12, 29, 2, 0, 0, 0, loc).Format(time.RFC3339); got != want {
		t.Fatalf("after the 6th bubble (cap reached): nextAt = %q, want %q (next bubble-day start)", got, want)
	}
	if st := sched.Snapshot(); st.FiredToday != 6 {
		t.Fatalf("firedToday after 6th bubble = %d, want 6", st.FiredToday)
	}

	stepTo(time.Date(2026, 12, 29, 1, 59, 59, 0, loc))
	if len(fires) != 6 {
		t.Fatalf("cap is per bubble day: nothing may fire in 00:00–01:59, got%s", bubbleFiresString(fires[6:]))
	}
	if st := sched.Snapshot(); st.FiredToday != 6 {
		t.Fatalf("firedToday at 01:59:59 = %d, want 6 (still bubble day 12-28)", st.FiredToday)
	}
	if got, want := sched.Snapshot().NextAt, time.Date(2026, 12, 29, 2, 0, 0, 0, loc).Format(time.RFC3339); got != want {
		t.Fatalf("nextAt at 01:59:59 = %q, want %q", got, want)
	}

	stepTo(time.Date(2026, 12, 29, 2, 2, 1, 0, loc))
	if len(fires) != 9 {
		t.Fatalf("expected 3 bubbles in 02:00–02:02 of the new bubble day (cap rolled at 02:00), got%s", bubbleFiresString(fires[6:]))
	}
	for i, want := range []time.Time{
		time.Date(2026, 12, 29, 2, 0, 0, 0, loc),
		time.Date(2026, 12, 29, 2, 1, 0, 0, loc),
		time.Date(2026, 12, 29, 2, 2, 0, 0, loc),
	} {
		f := fires[6+i]
		if f.slot != petSlotDay || !f.at.Equal(want) {
			t.Fatalf("new bubble day bubble %d = %s %s, want day at %s", i, f.at.Format("01-02 15:04:05"), f.slot, want.Format("01-02 15:04:05"))
		}
	}
	if got := sched.Snapshot().FiredToday; got != 3 {
		t.Fatalf("firedToday at 02:02:01 = %d, want 3 (new bubble day)", got)
	}
}

// TestPetBubbleDayCountCapSurvivesMidnightWithoutQuiet: a persisted count of
// 6 for bubble day 12-28 (countDate "2026-12-28", same JSON shape as before)
// still caps at 00:00–01:59 on 12-29 with quiet hours disabled; the count only
// rolls at the 02:00 boundary.
func TestPetBubbleDayCountCapSurvivesMidnightWithoutQuiet(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := quickBubbleConfig("00:00-00:00")
	cfg.MaxPerDay = 6
	statePath := filepath.Join(t.TempDir(), "pet-bubbles.json")
	raw := `{"dayCount":6,"countDate":"2026-12-28","lastFired":{"late":"2026-12-28"}}`
	if err := os.WriteFile(statePath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	wantBoundary := time.Date(2026, 12, 29, 2, 0, 0, 0, loc).Format(time.RFC3339)

	tc := newBubbleTestClock(time.Date(2026, 12, 28, 23, 30, 0, 0, loc))
	var fires []bubbleFire
	sched := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Show: func(text, _ string, _ time.Duration) {
			fires = append(fires, bubbleFire{at: tc.lastFire, slot: bubbleTestLine[text]})
		},
		Now:   tc.Now,
		After: tc.After,
		IntN:  func(int) int { return 0 },
	})
	defer sched.Close()
	sched.Start()
	if st := sched.Snapshot(); st.FiredToday != 6 || st.NextAt != wantBoundary {
		t.Fatalf("start at 23:30 with cap reached: firedToday=%d nextAt=%q, want 6 / %q", st.FiredToday, st.NextAt, wantBoundary)
	}
	for tc.Now().Before(time.Date(2026, 12, 29, 0, 30, 0, 0, loc)) {
		tc.clock.Advance(time.Second)
	}
	if len(fires) != 0 {
		t.Fatalf("cap must hold across midnight (00:00–01:59 is still bubble day 12-28), got%s", bubbleFiresString(fires))
	}
	if st := sched.Snapshot(); st.FiredToday != 6 || st.NextAt != wantBoundary {
		t.Fatalf("at 00:30: firedToday=%d nextAt=%q, want 6 / %q", st.FiredToday, st.NextAt, wantBoundary)
	}

	// Restart in the middle of 00:00–01:59: still capped, still parked on 02:00.
	sched.Close()
	sched2 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: statePath,
		Config:    func() config.PetBubblesConfig { return cfg },
		Show: func(text, _ string, _ time.Duration) {
			fires = append(fires, bubbleFire{at: tc.lastFire, slot: bubbleTestLine[text]})
		},
		Now:   tc.Now,
		After: tc.After,
		IntN:  func(int) int { return 0 },
	})
	defer sched2.Close()
	sched2.Start()
	if st := sched2.Snapshot(); st.FiredToday != 6 || st.NextAt != wantBoundary {
		t.Fatalf("restart at 00:30: firedToday=%d nextAt=%q, want 6 / %q", st.FiredToday, st.NextAt, wantBoundary)
	}
	for tc.Now().Before(time.Date(2026, 12, 29, 2, 0, 2, 0, loc)) {
		tc.clock.Advance(time.Second)
	}
	if len(fires) != 1 || fires[0].slot != petSlotDay || !fires[0].at.Equal(time.Date(2026, 12, 29, 2, 0, 0, 0, loc)) {
		t.Fatalf("expected exactly one bubble at the 02:00:00 bubble-day boundary (cap rolls there), got%s", bubbleFiresString(fires))
	}
	if got := sched2.Snapshot().FiredToday; got != 1 {
		t.Fatalf("firedToday after the 02:00 bubble = %d, want 1 (rolled DayCount)", got)
	}
}

// TestPetBubbleQuietEndsAt0200NoDoubleFire: quiet=00:00-02:00 covers 00:00–01:59
// and ends exactly on the bubble-day boundary. After the 23:00 late bubble the
// scheduler parks on 02:00 and fires one regular day bubble there — not the
// 23:00 late window again.
func TestPetBubbleQuietEndsAt0200NoDoubleFire(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := quickBubbleConfig("00:00-02:00")
	sched, fires := runBubbleClock(t, filepath.Join(t.TempDir(), "pet-bubbles.json"), time.Date(2026, 12, 28, 23, 0, 0, 0, loc), cfg, func(n int) int { return 0 }, time.Date(2026, 12, 29, 0, 5, 0, 0, loc))
	defer sched.Close()
	if len(fires) != 1 || fires[0].slot != petSlotLate || !fires[0].at.Equal(time.Date(2026, 12, 28, 23, 0, 3, 0, loc)) {
		t.Fatalf("expected only the 23:00:03 late bubble, got%s", bubbleFiresString(fires))
	}
	if got, want := sched.Snapshot().NextAt, time.Date(2026, 12, 29, 2, 0, 0, 0, loc).Format(time.RFC3339); got != want {
		t.Fatalf("nextAt = %q, want %q", got, want)
	}
	// Restart mid-quiet at 01:00: still parked on 02:00, nothing fires before it.
	tc := newBubbleTestClock(time.Date(2026, 12, 29, 1, 0, 0, 0, loc))
	var later []bubbleFire
	sched2 := newPetBubbleScheduler(petBubbleOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-bubbles-2.json"),
		Config:    func() config.PetBubblesConfig { return cfg },
		Show: func(text, _ string, _ time.Duration) {
			later = append(later, bubbleFire{at: tc.lastFire, slot: bubbleTestLine[text]})
		},
		Now:   tc.Now,
		After: tc.After,
		IntN:  func(int) int { return 0 },
	})
	defer sched2.Close()
	sched2.Start()
	if got, want := sched2.Snapshot().NextAt, time.Date(2026, 12, 29, 2, 0, 0, 0, loc).Format(time.RFC3339); got != want {
		t.Fatalf("start at 01:00 with quiet 00:00-02:00: nextAt = %q, want %q", got, want)
	}
	for tc.Now().Before(time.Date(2026, 12, 29, 2, 0, 1, 0, loc)) {
		tc.clock.Advance(time.Second)
	}
	if len(later) != 1 || later[0].slot != petSlotDay || !later[0].at.Equal(time.Date(2026, 12, 29, 2, 0, 0, 0, loc)) {
		t.Fatalf("expected exactly one day bubble at 02:00, got%s", bubbleFiresString(later))
	}
}

// TestPetBubbleMaxPerDayCapReportsNextBubbleDayStart checks the raw wake time
// with the cap reached is the next bubble-day start (02:00), both before and
// after midnight.
func TestPetBubbleMaxPerDayCapReportsNextBubbleDayStart(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cfg := config.DefaultSystemCapabilities().Fun.PetBubbles // quiet 00:00-07:00
	at := time.Date(2026, 12, 28, 18, 0, 0, 0, loc)
	sched := newPetBubbleScheduler(petBubbleOptions{
		Config: func() config.PetBubblesConfig { return cfg },
		Now:    func() time.Time { return at },
		After:  func(time.Duration, func()) func() { return func() {} },
	})
	defer sched.Close()
	sched.state.DayCount = cfg.MaxPerDay
	sched.state.CountDate = "2026-12-28"
	// 18:00, cap reached -> next bubble day starts 12-29 02:00; the default
	// quiet hours (00:00-07:00) push the wake on to 07:00.
	if got := sched.computeNextWakeLocked(at, cfg); !got.Equal(time.Date(2026, 12, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("computeNextWakeLocked(18:00, cap reached) = %s, want 12-29 07:00 (02:00 boundary, clamped by quiet hours)", got.Format("01-02 15:04"))
	}
	// 00:30 on 12-29 still belongs to bubble day 12-28 -> boundary 02:00 today;
	// with the default quiet hours 00:00-07:00 that is pushed on to 07:00, with
	// quiet hours disabled the wake itself is the 02:00 boundary.
	if got := sched.computeNextWakeLocked(time.Date(2026, 12, 29, 0, 30, 0, 0, loc), cfg); !got.Equal(time.Date(2026, 12, 29, 7, 0, 0, 0, loc)) {
		t.Fatalf("computeNextWakeLocked(00:30, cap reached, quiet 00:00-07:00) = %s, want 12-29 07:00", got.Format("01-02 15:04"))
	}
	noQuiet := quickBubbleConfig("00:00-00:00")
	if got := sched.computeNextWakeLocked(time.Date(2026, 12, 29, 0, 30, 0, 0, loc), noQuiet); !got.Equal(time.Date(2026, 12, 29, 2, 0, 0, 0, loc)) {
		t.Fatalf("computeNextWakeLocked(00:30, cap reached, quiet disabled) = %s, want 12-29 02:00", got.Format("01-02 15:04"))
	}
	if got := sched.computeNextWakeLocked(at, noQuiet); !got.Equal(time.Date(2026, 12, 29, 2, 0, 0, 0, loc)) {
		t.Fatalf("computeNextWakeLocked(18:00, cap reached, quiet disabled) = %s, want 12-29 02:00", got.Format("01-02 15:04"))
	}
}
