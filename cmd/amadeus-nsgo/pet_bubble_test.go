package main

import (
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
