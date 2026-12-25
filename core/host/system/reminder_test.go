package system

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeTimerEntry struct {
	when    time.Time
	fn      func()
	stopped bool
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimerEntry
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration, fn func()) func() {
	c.mu.Lock()
	entry := &fakeTimerEntry{when: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, entry)
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		entry.stopped = true
		c.mu.Unlock()
	}
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	for {
		var nextIdx = -1
		var earliest time.Time
		for i, entry := range c.timers {
			if entry.stopped || entry.when.After(target) {
				continue
			}
			if nextIdx == -1 || entry.when.Before(earliest) {
				nextIdx = i
				earliest = entry.when
			}
		}
		if nextIdx == -1 {
			c.now = target
			c.mu.Unlock()
			return
		}
		entry := c.timers[nextIdx]
		entry.stopped = true
		c.now = entry.when
		fn := entry.fn
		c.mu.Unlock()
		fn()
		c.mu.Lock()
	}
}

type fakeHost struct {
	mu            sync.Mutex
	notifications []Notification
	notifyErr     error
}

func (h *fakeHost) Notify(n Notification) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notifications = append(h.notifications, n)
	return h.notifyErr
}
func (h *fakeHost) NotificationPermission() (string, error)        { return "granted", nil }
func (h *fakeHost) RequestNotificationPermission() (string, error) { return "granted", nil }
func (h *fakeHost) PermissionStatus(string) (string, error)        { return "granted", nil }
func (h *fakeHost) RequestPermission(string) (string, error)       { return "granted", nil }
func (h *fakeHost) OpenPermissionSettings(string) (bool, error)    { return true, nil }
func (h *fakeHost) OpenURL(string) error                           { return nil }
func (h *fakeHost) ClipboardRead() (string, error)                 { return "", nil }
func (h *fakeHost) ClipboardWrite(string) error                    { return nil }

func (h *fakeHost) list() []Notification {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Notification(nil), h.notifications...)
}

func intPtr(v int) *int       { return &v }
func boolPtr(v bool) *bool    { return &v }
func strPtr(v string) *string { return &v }

func TestReminderCreateFireRepeatUpdateDelete(t *testing.T) {
	start := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC) // Friday (ISO 5)
	clock := newFakeClock(start)
	host := &fakeHost{}
	path := filepath.Join(t.TempDir(), "reminders.json")
	var globalEnabled, soundOn atomic.Bool
	globalEnabled.Store(true)
	soundOn.Store(false)

	svc := NewReminderService(ReminderOptions{
		Host:    host,
		Path:    path,
		Enabled: globalEnabled.Load,
		Sound:   soundOn.Load,
		Now:     clock.Now,
		After:   clock.After,
	})
	defer svc.Close()

	// Validation errors.
	if _, err := svc.Create(CreateInput{InMinutes: intPtr(5)}); err == nil {
		t.Fatal("expected error for missing body")
	}
	if _, err := svc.Create(CreateInput{Body: "past", At: start.Add(-time.Minute).Format(time.RFC3339)}); err == nil {
		t.Fatal("expected error for past time")
	}
	if _, err := svc.Create(CreateInput{Body: "bad time", Time: "25:99"}); err == nil {
		t.Fatal("expected error for invalid HH:MM")
	}

	// Once reminder via in_minutes.
	rOnce, err := svc.Create(CreateInput{Body: "喝水", InMinutes: intPtr(10)})
	if err != nil {
		t.Fatalf("create once: %v", err)
	}
	if rOnce.Title != "提醒" || rOnce.Repeat != "once" || !rOnce.Enabled {
		t.Fatalf("unexpected once reminder: %+v", rOnce)
	}

	// Verify file permission 0600.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("reminders.json permissions leaked: %o", info.Mode().Perm())
	}

	// Advance 9m59s -> not fired yet.
	clock.Advance(9*time.Minute + 59*time.Second)
	if len(host.list()) != 0 {
		t.Fatalf("fired too early: %+v", host.list())
	}

	// Advance 1s -> fires once with Silent=true (soundOn=false) and disables itself.
	clock.Advance(time.Second)
	notifs := host.list()
	if len(notifs) != 1 || notifs[0].ID != "amadeus:reminder:"+rOnce.ID || !notifs[0].Silent || notifs[0].Body != "喝水" {
		t.Fatalf("unexpected notification: %+v", notifs)
	}
	got, ok := svc.Get(rOnce.ID)
	if !ok || got.Enabled || got.LastFiredAt == "" {
		t.Fatalf("once reminder should be disabled with lastFiredAt: %+v", got)
	}
	clock.Advance(time.Hour)
	if len(host.list()) != 1 {
		t.Fatalf("once reminder fired twice")
	}

	// Daily reminder via Time ("09:30" -> next day since clock is now 10:10).
	soundOn.Store(true)
	rDaily, err := svc.Create(CreateInput{Title: "早报", Body: "看新闻", Time: "09:30", Repeat: "daily"})
	if err != nil {
		t.Fatalf("create daily: %v", err)
	}
	wantDaily := time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC).Format(time.RFC3339)
	if rDaily.At != wantDaily {
		t.Fatalf("daily at = %s, want %s", rDaily.At, wantDaily)
	}
	clock.Advance(24 * time.Hour)
	if len(host.list()) != 2 || host.list()[1].Silent {
		t.Fatalf("daily should fire once with sound enabled: %+v", host.list())
	}
	gotDaily, _ := svc.Get(rDaily.ID)
	wantDaily2 := time.Date(2026, 12, 27, 9, 30, 0, 0, time.UTC).Format(time.RFC3339)
	if !gotDaily.Enabled || gotDaily.At != wantDaily2 {
		t.Fatalf("daily next at = %s, want %s", gotDaily.At, wantDaily2)
	}

	// Weekly reminder: disable via Update -> does not fire; re-enable -> fires.
	rWeekly, err := svc.Create(CreateInput{Body: "周报", Time: "11:00", Repeat: "weekly", Weekday: 1})
	if err != nil {
		t.Fatalf("create weekly: %v", err)
	}
	if _, err := svc.Update(rWeekly.ID, ReminderPatch{Enabled: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	beforeCount := len(host.list())
	clock.Advance(7 * 24 * time.Hour)
	// Daily fired 7 times, weekly should not have fired.
	for _, n := range host.list()[beforeCount:] {
		if strings.HasSuffix(n.ID, rWeekly.ID) {
			t.Fatalf("disabled weekly reminder should not fire")
		}
	}

	// Delete daily -> stops firing.
	if err := svc.Delete(rDaily.ID); err != nil {
		t.Fatal(err)
	}
	afterDelete := len(host.list())
	clock.Advance(48 * time.Hour)
	if len(host.list()) != afterDelete {
		t.Fatalf("deleted reminder still fired")
	}

	// Master enabled=false suppresses notification.
	rSuppressed, err := svc.Create(CreateInput{Body: "静音", InMinutes: intPtr(5)})
	if err != nil {
		t.Fatal(err)
	}
	globalEnabled.Store(false)
	clock.Advance(10 * time.Minute)
	if len(host.list()) != afterDelete {
		t.Fatalf("reminder should not notify when master switch is false")
	}
	if got, _ := svc.Get(rSuppressed.ID); got.Enabled {
		t.Fatalf("suppressed once reminder should be marked disabled")
	}
}

func TestReminderRestartRecoveryMissedPolicyAndIdempotency(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")

	// 1. Create reminders and test ClientRequestID idempotency.
	c1 := newFakeClock(base)
	h1 := &fakeHost{}
	s1 := NewReminderService(ReminderOptions{Host: h1, Path: path, Now: c1.Now, After: c1.After})
	r1, err := s1.Create(CreateInput{Body: "3 分钟后", InMinutes: intPtr(3), ClientRequestID: "req-abc"})
	if err != nil {
		t.Fatal(err)
	}
	r1Dup, err := s1.Create(CreateInput{Body: "3 分钟后", InMinutes: intPtr(3), ClientRequestID: "req-abc"})
	if err != nil {
		t.Fatal(err)
	}
	if r1Dup.ID != r1.ID {
		t.Fatalf("idempotency failed: %s != %s", r1Dup.ID, r1.ID)
	}
	rOld, err := s1.Create(CreateInput{Body: "1 分钟后", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	rFuture, err := s1.Create(CreateInput{Body: "20 分钟后", InMinutes: intPtr(20)})
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()

	// 2. Restart 7 minutes later with fireOnce: r1 (4m overdue <= 5m) fires once; rOld (6m overdue > 5m) skipped; rFuture scheduled.
	c2 := newFakeClock(base.Add(7 * time.Minute))
	h2 := &fakeHost{}
	s2 := NewReminderService(ReminderOptions{
		Host:         h2,
		Path:         path,
		Now:          c2.Now,
		After:        c2.After,
		MissedPolicy: "fireOnce",
	})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()

	notifs := h2.list()
	if len(notifs) != 1 || notifs[0].ID != "amadeus:reminder:"+r1.ID {
		t.Fatalf("fireOnce expected only r1, got %+v", notifs)
	}
	if gotOld, _ := s2.Get(rOld.ID); gotOld.Enabled || gotOld.LastFiredAt != "" {
		t.Fatalf("rOld (>5m overdue) should be skipped & disabled: %+v", gotOld)
	}
	// Advance 13m -> rFuture fires.
	c2.Advance(13 * time.Minute)
	if len(h2.list()) != 2 || h2.list()[1].ID != "amadeus:reminder:"+rFuture.ID {
		t.Fatalf("recovered future reminder did not fire: %+v", h2.list())
	}

	// 3. MissedPolicy "skip" never fires overdue reminders.
	pathSkip := filepath.Join(t.TempDir(), "skip.json")
	c3 := newFakeClock(base)
	s3 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: pathSkip, Now: c3.Now, After: c3.After})
	_, err = s3.Create(CreateInput{Body: "skip me", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	s3.Close()

	c4 := newFakeClock(base.Add(2 * time.Minute))
	h4 := &fakeHost{}
	s4 := NewReminderService(ReminderOptions{Host: h4, Path: pathSkip, Now: c4.Now, After: c4.After, MissedPolicy: "skip"})
	if err := s4.Load(); err != nil {
		t.Fatal(err)
	}
	s4.Start()
	defer s4.Close()
	if len(h4.list()) != 0 {
		t.Fatalf("skip policy should not fire overdue reminder: %+v", h4.list())
	}
}

func TestReminderConcurrentCreate(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	svc := NewReminderService(ReminderOptions{
		Host:  &fakeHost{},
		Path:  filepath.Join(t.TempDir(), "concurrent.json"),
		Now:   clock.Now,
		After: clock.After,
	})
	defer svc.Close()

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := svc.Create(CreateInput{
				Body:      fmt.Sprintf("item-%d", i),
				InMinutes: intPtr(i + 1),
			}); err != nil {
				t.Errorf("concurrent create %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if got := len(svc.List()); got != 12 {
		t.Fatalf("expected 12 reminders, got %d", got)
	}
}

// TestWeeklyFirstOccurrenceAlignsToWeekday covers S5: a weekly reminder created
// with an explicit `at` on another weekday lands on the requested weekday.
func TestWeeklyFirstOccurrenceAlignsToWeekday(t *testing.T) {
	// 2026-12-25 is a Friday (ISO 5).
	start := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	clock := newFakeClock(start)
	host := &fakeHost{}
	svc := NewReminderService(ReminderOptions{Host: host, Path: filepath.Join(t.TempDir(), "r.json"), Now: clock.Now, After: clock.After})
	defer svc.Close()

	// at = Friday 10:00, weekday = Monday (1) -> first occurrence Monday 2026-12-28 10:00.
	r, err := svc.Create(CreateInput{Body: "周报", At: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC).Format(time.RFC3339), Repeat: "weekly", Weekday: 1})
	if err != nil {
		t.Fatal(err)
	}
	want := "2026-12-28T10:00:00Z"
	if r.At != want || r.Weekday != 1 {
		t.Fatalf("weekly at=%s weekday=%d, want %s weekday=1", r.At, r.Weekday, want)
	}
	// Fires on Monday, not Friday.
	clock.Advance(20 * time.Hour)
	if len(host.list()) != 0 {
		t.Fatalf("weekly reminder fired on the wrong weekday: %+v", host.list())
	}
	clock.Advance(25 * time.Hour) // Saturday 10:00 -> Monday 10:00 was 2 days earlier
	clock.Advance(2 * 24 * time.Hour)
	if len(host.list()) != 1 {
		t.Fatalf("weekly reminder did not fire on Monday: %+v", host.list())
	}
	// Updating weekday re-aligns the next occurrence.
	if _, err := svc.Update(r.ID, ReminderPatch{Weekday: intPtr(3)}); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Get(r.ID)
	at, _ := time.Parse(time.RFC3339, got.At)
	if int(at.Weekday()) != 3 {
		t.Fatalf("after weekday update, at=%s is not Wednesday", got.At)
	}
}

// TestMissedDeliveryFailureIsRetriedAndNotConsumed covers B1/B4: a missed
// one-time reminder whose notification fails stays enabled and is retried; it
// is consumed only after a successful delivery.
func TestMissedDeliveryFailureIsRetriedAndNotConsumed(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")

	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	created, err := s1.Create(CreateInput{Body: "喝水", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()

	// Restart 2 minutes later: missed within the 5-minute window; host fails.
	c2 := newFakeClock(base.Add(2 * time.Minute))
	h2 := &fakeHost{notifyErr: errors.New("notification daemon unavailable")}
	s2 := NewReminderService(ReminderOptions{Host: h2, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()

	got, _ := s2.Get(created.ID)
	if !got.Enabled {
		t.Fatalf("failed missed delivery must not consume a one-time reminder: %+v", got)
	}
	if got.DeliveryStatus != "failed" || got.DeliveryError == "" {
		t.Fatalf("delivery failure not recorded: %+v", got)
	}
	if len(h2.list()) != 1 {
		t.Fatalf("expected one delivery attempt, got %d", len(h2.list()))
	}

	// Host recovers: the retry (30s later) delivers and consumes it.
	h2.mu.Lock()
	h2.notifyErr = nil
	h2.mu.Unlock()
	c2.Advance(30 * time.Second)
	if len(h2.list()) != 2 {
		t.Fatalf("expected retry delivery, got %d attempts", len(h2.list()))
	}
	got, _ = s2.Get(created.ID)
	if got.Enabled || got.DeliveryStatus != "delivered" || got.LastFiredAt == "" {
		t.Fatalf("successful retry should consume the reminder: %+v", got)
	}
	// No further retries after success.
	c2.Advance(time.Minute)
	if len(h2.list()) != 2 {
		t.Fatalf("unexpected extra retry after success: %d", len(h2.list()))
	}
}

// TestMissedDeliveryWindowExpires covers the retry window: when the host never
// recovers, the missed occurrence is dropped after the 5-minute window.
func TestMissedDeliveryWindowExpires(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	created, _ := s1.Create(CreateInput{Body: "喝水", InMinutes: intPtr(1)})
	s1.Close()

	c2 := newFakeClock(base.Add(1 * time.Minute))
	h2 := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h2, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	c2.Advance(6 * time.Minute)
	got, _ := s2.Get(created.ID)
	if got.Enabled {
		t.Fatalf("missed reminder must be disabled once the retry window expires: %+v", got)
	}
	if got.DeliveryStatus != "failed" {
		t.Fatalf("expected failed status, got %+v", got)
	}
}

// TestFireOnceAppliesOnlyToOnce covers S6: overdue daily/weekly reminders
// advance to the next occurrence; only one-time reminders use the 5-minute
// fireOnce catch-up.
func TestFireOnceAppliesOnlyToOnce(t *testing.T) {
	base := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	daily, err := s1.Create(CreateInput{Body: "早报", At: base.Add(time.Minute).Format(time.RFC3339), Repeat: "daily"})
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()

	c2 := newFakeClock(base.Add(3 * time.Minute)) // 2 minutes overdue
	h2 := &fakeHost{}
	s2 := NewReminderService(ReminderOptions{Host: h2, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	if len(h2.list()) != 0 {
		t.Fatalf("repeated reminders are not caught up on start: %+v", h2.list())
	}
	got, _ := s2.Get(daily.ID)
	want := base.Add(24*time.Hour + time.Minute).Format(time.RFC3339)
	if got.At != want || !got.Enabled {
		t.Fatalf("daily should advance to next occurrence %s: %+v", want, got)
	}
}

// TestLoadInvalidatesOldTimers covers S7: loading a new list stops timers from
// the previous list.
func TestLoadInvalidatesOldTimers(t *testing.T) {
	base := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	clock := newFakeClock(base)
	h := &fakeHost{}
	svc := NewReminderService(ReminderOptions{Host: h, Path: path, Now: clock.Now, After: clock.After})
	defer svc.Close()
	created, err := svc.Create(CreateInput{Body: "a", InMinutes: intPtr(10)})
	if err != nil {
		t.Fatal(err)
	}
	// Overwrite the file with an empty list and reload: the old timer must not fire.
	if err := os.WriteFile(path, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	clock.Advance(20 * time.Minute)
	if len(h.list()) != 0 {
		t.Fatalf("timer from previous Load fired: %+v", h.list())
	}
	if _, ok := svc.Get(created.ID); ok {
		t.Fatal("reloaded list should not contain the removed reminder")
	}
	// A new reminder with a fresh id works and schedules.
	if _, err := svc.Create(CreateInput{Body: "b", InMinutes: intPtr(1)}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	if len(h.list()) != 1 || h.list()[0].Body != "b" {
		t.Fatalf("reminder after reload did not fire: %+v", h.list())
	}
}

// TestCorruptRemindersFileIsNotOverwritten covers S8: an unparseable file is
// reported and never overwritten by later writes.
func TestCorruptRemindersFileIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reminders.json")
	corrupt := []byte(`[{"id":"r-1","body":"old","broken":`)
	if err := os.WriteFile(path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	svc := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: clock.Now, After: clock.After})
	defer svc.Close()
	err := svc.Load()
	if !errors.Is(err, ErrCorruptFile) {
		t.Fatalf("Load on corrupt file: %v, want ErrCorruptFile", err)
	}
	if _, err := svc.Create(CreateInput{Body: "new", InMinutes: intPtr(5)}); !errors.Is(err, ErrCorruptFile) {
		t.Fatalf("Create must refuse to overwrite a corrupt reminders file: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(corrupt) {
		t.Fatalf("corrupt file was modified: %q", after)
	}
	// Once the file is repaired, a fresh process loads it normally.
	if err := os.WriteFile(path, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	svc2 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: clock.Now, After: clock.After})
	defer svc2.Close()
	if err := svc2.Load(); err != nil {
		t.Fatalf("Load on repaired file: %v", err)
	}
	if _, err := svc2.Create(CreateInput{Body: "new", InMinutes: intPtr(5)}); err != nil {
		t.Fatalf("Create after repair: %v", err)
	}
}
