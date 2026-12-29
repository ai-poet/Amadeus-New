package system

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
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
	svc.Start() // timers arm only once the notification host is attached (R-S1)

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
	// Windows 不实现 POSIX 权限位，权限断言仅在有意义的平台上执行。
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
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
	svc.Start()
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
	svc.Start()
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

// TestReminderStateIsQuiescentAfterDeliveryResults guards the async delivery
// result application: state returned by Get/List right after a firing already
// reflects the result.
func TestReminderStateIsQuiescentAfterDeliveryResults(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	rem, _ := s1.Create(CreateInput{Body: "喝水", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	c2 := newFakeClock(base.Add(2 * time.Minute))
	h2 := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h2, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	got, _ := s2.Get(rem.ID)
	if got.DeliveryStatus != "failed" || got.LastFiredAt != "" || !got.Enabled {
		t.Fatalf("state after first failed catch-up delivery: %+v", got)
	}
	// Retries follow the per-entry schedule while the host stays down: the
	// initial attempt at +2m, retries 30s (+2m30s) and 2m later (+4m30s); the
	// next retry would be +5m later, clamped to the window end (+6m) where the
	// occurrence expires instead of being delivered.
	for i := 0; i < 20 && len(h2.list()) < 5; i++ {
		c2.Advance(15 * time.Second)
	}
	if tries := len(h2.list()); tries != 3 {
		t.Fatalf("expected 3 attempts within the window, got %d", tries)
	}
	got, _ = s2.Get(rem.ID)
	if got.Enabled {
		t.Fatalf("missed reminder must be skipped after its retry budget: %+v", got)
	}
}

// TestMissedRetriesAreIndependentPerReminder covers R-B6: each pending missed
// reminder owns its next retry time, deadline and attempt count; a failure of
// one entry never moves another entry's retry time.
func TestMissedRetriesAreIndependentPerReminder(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	// A is due at +1m, B at +2m.
	aRem, _ := s1.Create(CreateInput{Body: "A", At: base.Add(time.Minute).Format(time.RFC3339)})
	bRem, _ := s1.Create(CreateInput{Body: "B", At: base.Add(2 * time.Minute).Format(time.RFC3339)})
	s1.Close()

	// Restart at +1m30s: A is 30s overdue (missed catch-up) and B is scheduled.
	// Both fail; A's retry is +2m, B's is +2m30s.
	c2 := newFakeClock(base.Add(90 * time.Second))
	h := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()

	// A's missed catch-up at Start: retry +30s later (+2m).
	s2.mu.Lock()
	nextA := s2.pendingMissed[aRem.ID].nextRetryAt
	s2.mu.Unlock()
	if want := base.Add(2 * time.Minute); !nextA.Equal(want) {
		t.Fatalf("A next retry after first failure = %s, want %s", nextA.Format("15:04:05"), want.Format("15:04:05"))
	}
	// +2m: A retries (fails; its second failure schedules +2m later = +4m) and
	// B fires its scheduled attempt (fails; B's retry is +30s = +2m30s).
	c2.Advance(29 * time.Second)
	c2.Advance(time.Second)
	s2.mu.Lock()
	nextA = s2.pendingMissed[aRem.ID].nextRetryAt
	s2.mu.Unlock()
	if want := base.Add(4 * time.Minute); !nextA.Equal(want) {
		t.Fatalf("A next retry after second failure = %s, want %s", nextA.Format("15:04:05"), want.Format("15:04:05"))
	}
	gotB, _ := s2.Get(bRem.ID)
	if gotB.Enabled || gotB.DeliveryStatus != "failed" {
		t.Fatalf("B's attempted scheduled delivery should be consumed+failed: %+v", gotB)
	}
	// Host recovers: A's own retry at +4m delivers A, with B's outcome not
	// disturbing it.
	h.mu.Lock()
	h.notifyErr = nil
	h.mu.Unlock()
	c2.Advance(2 * time.Minute)
	gotA, _ := s2.Get(aRem.ID)
	if gotA.Enabled || gotA.DeliveryStatus != "delivered" || gotA.LastFiredAt == "" {
		t.Fatalf("A should be delivered at its own retry (+4m): %+v", gotA)
	}
}

// hostFuncNotify adapts a function to Host (Notify only).
type hostFuncNotify func(Notification) error

func (f hostFuncNotify) Notify(n Notification) error                  { return f(n) }
func (hostFuncNotify) NotificationPermission() (string, error)        { return "granted", nil }
func (hostFuncNotify) RequestNotificationPermission() (string, error) { return "granted", nil }
func (hostFuncNotify) PermissionStatus(string) (string, error)        { return "granted", nil }
func (hostFuncNotify) RequestPermission(string) (string, error)       { return "granted", nil }
func (hostFuncNotify) OpenPermissionSettings(string) (bool, error)    { return true, nil }
func (hostFuncNotify) OpenURL(string) error                           { return nil }
func (hostFuncNotify) ClipboardRead() (string, error)                 { return "", nil }
func (hostFuncNotify) ClipboardWrite(string) error                    { return nil }

// TestMissedWindowExpiryLeavesNoSuccessTimestamp covers R-S2: a skipped missed
// occurrence (window expired) records the failure but no lastFiredAt, while a
// successful catch-up does record it.
func TestMissedWindowExpiryLeavesNoSuccessTimestamp(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	rem, _ := s1.Create(CreateInput{Body: "喝水", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	c2 := newFakeClock(base.Add(2 * time.Minute))
	s2 := NewReminderService(ReminderOptions{Host: &fakeHost{notifyErr: errors.New("down")}, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	c2.Advance(5 * time.Minute) // past the window (ends base+6m)
	got, _ := s2.Get(rem.ID)
	if got.LastFiredAt != "" {
		t.Fatalf("skipped missed occurrence must not record lastFiredAt: %+v", got)
	}
	if got.Enabled || got.DeliveryStatus != "failed" {
		t.Fatalf("after window expiry the missed occurrence should be disabled+failed: %+v", got)
	}
}

// TestMasterSwitchOffPausesPendingMissed covers R-S2: switching the reminders
// master switch off while a missed occurrence is pending holds it (no retry
// attempt, state stays enabled) and re-enabling delivers it.
func TestMasterSwitchOffPausesPendingMissed(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	rem, _ := s1.Create(CreateInput{Body: "喝水", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	var enabled atomic.Bool
	enabled.Store(true)
	c2 := newFakeClock(base.Add(2 * time.Minute))
	h := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Enabled: enabled.Load, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	if attempts := len(h.list()); attempts != 1 {
		t.Fatalf("initial attempts = %d", attempts)
	}
	enabled.Store(false)
	c2.Advance(time.Minute)
	if got := len(h.list()); got != 1 {
		t.Fatalf("no retries while the master switch is off: %d attempts", got)
	}
	got, _ := s2.Get(rem.ID)
	if !got.Enabled {
		t.Fatalf("pending missed reminder must stay enabled while paused: %+v", got)
	}
	// Switch on via the service entry point (the capabilities PUT path calls
	// ReconcileEnabled — no reminder edit needed). The pending occurrence is
	// overdue for its next retry and is delivered.
	enabled.Store(true)
	h.mu.Lock()
	h.notifyErr = nil
	h.mu.Unlock()
	s2.ReconcileEnabled()
	c2.Advance(time.Second)
	got, _ = s2.Get(rem.ID)
	if got.Enabled || got.DeliveryStatus != "delivered" {
		t.Fatalf("pending occurrence should be delivered after re-enabling: %+v", got)
	}
}

// TestScheduledDeliveryEmitsOnChangeOnce covers R-S9: a scheduled firing emits
// OnChange exactly once after the delivery result is recorded (and the window
// expiry skip emits it too).
func TestScheduledDeliveryEmitsOnChangeOnce(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	h := &fakeHost{}
	var changes atomic.Int32
	svc := NewReminderService(ReminderOptions{
		Host:     h,
		Path:     filepath.Join(t.TempDir(), "r.json"),
		Now:      clock.Now,
		After:    clock.After,
		OnChange: func() { changes.Add(1) },
	})
	defer svc.Close()
	svc.Start()
	if _, err := svc.Create(CreateInput{Body: "喝水", InMinutes: intPtr(1)}); err != nil {
		t.Fatal(err)
	}
	before := changes.Load()
	clock.Advance(time.Minute)
	if got := changes.Load() - before; got != 1 {
		t.Fatalf("one firing should emit OnChange once, got %d", got)
	}
	if len(h.list()) != 1 {
		t.Fatalf("notifications = %d", len(h.list()))
	}
}

// TestCreateBeforeStartIsReconciledByStart covers R-S1: a reminder created (and
// persisted) before Start must not be delivered by a pre-Start timer; Start
// re-reconciles the list (a future item gets a fresh timer, a just-missed
// one-time item is caught up or skipped per policy).
func TestCreateBeforeStartIsReconciledByStart(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	clock := newFakeClock(base)
	h := &fakeHost{}
	svc := NewReminderService(ReminderOptions{Host: h, Path: path, Now: clock.Now, After: clock.After, MissedPolicy: "fireOnce"})
	defer svc.Close()
	justMissed, err := svc.Create(CreateInput{Body: "A", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	future, err := svc.Create(CreateInput{Body: "B", InMinutes: intPtr(10)})
	if err != nil {
		t.Fatal(err)
	}
	// The pre-Start timer for A fires at +1m while the host is not attached:
	// no notification may be attempted before Start.
	clock.Advance(time.Minute)
	if len(h.list()) != 0 {
		t.Fatalf("pre-Start timer fired before Start: %+v", h.list())
	}
	// Start (attach) at +1m30s: A is 30s late -> fireOnce catch-up; B stays scheduled.
	clock.Advance(30 * time.Second)
	svc.Start()
	if got := len(h.list()); got != 1 || h.list()[0].Body != "A" {
		t.Fatalf("Start should catch up the just-missed reminder A: %+v", h.list())
	}
	gotA, _ := svc.Get(justMissed.ID)
	if gotA.Enabled || gotA.DeliveryStatus != "delivered" {
		t.Fatalf("A should be consumed after the catch-up delivery: %+v", gotA)
	}
	// B still fires at its scheduled time (+10m).
	clock.Advance(9 * time.Minute)
	if got := len(h.list()); got != 2 || h.list()[1].Body != "B" {
		t.Fatalf("B should fire at its scheduled time after Start: %+v", h.list())
	}
	gotB, _ := svc.Get(future.ID)
	if gotB.Enabled || gotB.DeliveryStatus != "delivered" {
		t.Fatalf("B should be consumed once delivered: %+v", gotB)
	}
}

// TestCreateBeforeStartFromFileIsReconciledByLoadAndStart covers R-S6/R-S1:
// Load() after a successful read clears the read-only state (a repaired file
// is accepted), and a missing file replaces the previous list (old timers do
// not survive).
func TestLoadMissingFileReplacesListAndClearsReadOnly(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	path := filepath.Join(dir, "reminders.json")
	clock := newFakeClock(base)
	h := &fakeHost{}
	svc := NewReminderService(ReminderOptions{Host: h, Path: path, Now: clock.Now, After: clock.After})
	defer svc.Close()
	if _, err := svc.Create(CreateInput{Body: "old", InMinutes: intPtr(5)}); err != nil {
		t.Fatal(err)
	}
	// Simulate a corrupt file then repair it; the same instance must accept the
	// repaired file and clear read-only.
	if err := os.WriteFile(path, []byte(`[{`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(); !errors.Is(err, ErrCorruptFile) {
		t.Fatalf("Load corrupt: %v", err)
	}
	if _, err := svc.Update(mustFirstID(t, svc), ReminderPatch{Title: strPtr("x")}); !errors.Is(err, ErrCorruptFile) {
		t.Fatalf("write while corrupt should be refused: %v", err)
	}
	// Repaired file with a single new item: Load clears read-only and the list.
	if err := os.WriteFile(path, []byte(`[{"id":"r-new","body":"new","at":"2026-12-25T12:05:00Z","repeat":"once","enabled":true,"createdAt":"2026-12-25T12:00:00Z"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(); err != nil {
		t.Fatalf("Load repaired: %v", err)
	}
	if _, err := svc.Create(CreateInput{Body: "after-repair", InMinutes: intPtr(1)}); err != nil {
		t.Fatalf("writes must be accepted after a successful reload: %v", err)
	}
	// The file is now missing: Load replaces the list (empty) and stops timers.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(); err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	clock.Advance(10 * time.Minute)
	if len(h.list()) != 0 {
		t.Fatalf("timers from the previous list fired after Load(missing file): %+v", h.list())
	}
}

func mustFirstID(t *testing.T, s *ReminderService) string {
	t.Helper()
	list := s.List()
	if len(list) == 0 {
		t.Fatal("no reminders")
	}
	return list[0].ID
}

// TestUnrelatedCRUDDoesNotDisturbPendingRetry covers review-r3 B1: ordinary
// Create/Update of other reminders must not move another pending missed
// reminder's next retry time (no premature retries / budget exhaustion).
func TestUnrelatedCRUDDoesNotDisturbPendingRetry(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	aRem, _ := s1.Create(CreateInput{Body: "A", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	c2 := newFakeClock(base.Add(2 * time.Minute))
	h := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	// A's first attempt failed; its retry is scheduled 30s out (+2m30s).
	if got := len(h.list()); got != 1 {
		t.Fatalf("initial attempts = %d", got)
	}
	s2.mu.Lock()
	next := s2.pendingMissed[aRem.ID].nextRetryAt
	s2.mu.Unlock()
	if want := base.Add(150 * time.Second); !next.Equal(want) {
		t.Fatalf("A next retry = %s, want %s", next.Format("15:04:05"), want.Format("15:04:05"))
	}
	// Unrelated CRUD at the same instant must not trigger retries of A.
	for i := 0; i < 3; i++ {
		if _, err := s2.Create(CreateInput{Body: "other", InMinutes: intPtr(30 + i)}); err != nil {
			t.Fatal(err)
		}
		c2.Advance(time.Second) // execute zero-delay timers if any
	}
	if got := len(h.list()); got != 1 {
		t.Fatalf("unrelated CRUD triggered retries of A: %d attempts", got)
	}
	got, _ := s2.Get(aRem.ID)
	if !got.Enabled {
		t.Fatalf("A must stay pending: %+v", got)
	}
}

// TestMasterSwitchResumeViaSetEnabled covers review-r3 B1 scenario B: switching
// the master switch back on through the scheduler's ReconcileEnabled entry
// (the capabilities PUT path) re-arms pending catch-up deliveries without any
// reminder edit.
func TestMasterSwitchResumeViaSetEnabled(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	rem, _ := s1.Create(CreateInput{Body: "喝水", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	var enabled atomic.Bool
	enabled.Store(true)
	c2 := newFakeClock(base.Add(2 * time.Minute))
	h := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Enabled: enabled.Load, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	// Turn the switch off: no retry timer is armed.
	enabled.Store(false)
	s2.ReconcileEnabled()
	c2.Advance(time.Minute)
	if got := len(h.list()); got != 1 {
		t.Fatalf("no retries while the master switch is off: %d attempts", got)
	}
	// Turn it back on and let the host recover: the overdue retry fires.
	enabled.Store(true)
	h.mu.Lock()
	h.notifyErr = nil
	h.mu.Unlock()
	s2.ReconcileEnabled()
	c2.Advance(31 * time.Second)
	got, _ := s2.Get(rem.ID)
	if got.Enabled || got.DeliveryStatus != "delivered" {
		t.Fatalf("pending occurrence should be delivered after re-enabling: %+v", got)
	}
}

// TestMasterSwitchOffThenExpiredSkips covers B1: a pending entry paused by the
// switch-off is skipped (disabled+failed) once its window has passed when the
// switch comes back on.
func TestMasterSwitchOffThenExpiredSkips(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	rem, _ := s1.Create(CreateInput{Body: "喝水", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	var enabled atomic.Bool
	enabled.Store(true)
	c2 := newFakeClock(base.Add(2 * time.Minute))
	h := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Enabled: enabled.Load, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	enabled.Store(false)
	s2.ReconcileEnabled()
	c2.Advance(10 * time.Minute) // past the window (ends base+6m)
	if got := len(h.list()); got != 1 {
		t.Fatalf("no retries while disabled: %d", got)
	}
	enabled.Store(true)
	s2.ReconcileEnabled()
	c2.Advance(time.Second)
	got, _ := s2.Get(rem.ID)
	if got.Enabled || got.DeliveryStatus != "failed" {
		t.Fatalf("expired pending occurrence should be skipped on resume: %+v", got)
	}
}

// TestDeleteCancelsQueuedBatchDelivery covers review-r3 B3: reminders queued in
// one Start batch are re-checked at delivery time; a reminder deleted (or
// disabled) while the previous one is being notified is not sent.
func TestDeleteCancelsQueuedBatchDelivery(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	aRem, _ := s1.Create(CreateInput{Body: "A", At: base.Add(time.Minute).Format(time.RFC3339)})
	bRem, _ := s1.Create(CreateInput{Body: "B", At: base.Add(time.Minute).Add(time.Second).Format(time.RFC3339)})
	s1.Close()

	c2 := newFakeClock(base.Add(2 * time.Minute))
	var svc *ReminderService
	var sent []string
	// The Start batch iterates a map (order unspecified), so the first
	// delivered reminder is whichever arrives first: while it is being
	// delivered, the user deletes the other one.
	aID, bID := aRem.ID, bRem.ID
	h := hostFuncNotify(func(n Notification) error {
		sent = append(sent, n.Body)
		if len(sent) == 1 {
			if n.ID == "amadeus:reminder:"+aID {
				_ = svc.Delete(bID)
			} else {
				_ = svc.Delete(aID)
			}
		}
		return nil
	})
	svc = NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start()
	defer svc.Close()
	if len(sent) != 1 {
		t.Fatalf("deleted reminder must not be delivered: sent=%v", sent)
	}
	if len(svc.List()) != 1 {
		t.Fatalf("one reminder should remain after deleting the other: %+v", svc.List())
	}
}

// TestRepeatedMissedFailureDoesNotReEmitEvents covers review-r3 S6: repeated
// intermediate retry failures with the same status/error do not emit further
// OnChange events; a settle does.
func TestRepeatedMissedFailureDoesNotReEmitEvents(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	_, _ = s1.Create(CreateInput{Body: "喝水", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	c2 := newFakeClock(base.Add(2 * time.Minute))
	h := &fakeHost{notifyErr: errors.New("down")}
	var changes atomic.Int32
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce", OnChange: func() { changes.Add(1) }})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	first := changes.Load()
	if first != 1 {
		t.Fatalf("first failure should emit one OnChange, got %d", first)
	}
	// Retry at +30s fails with the same error again: no new event.
	c2.Advance(30 * time.Second)
	if got := changes.Load(); got != first {
		t.Fatalf("identical repeated failure must not emit OnChange: %d -> %d", first, got)
	}
	// Host recovers; the next retry (+2m later) delivers and emits once.
	h.mu.Lock()
	h.notifyErr = nil
	h.mu.Unlock()
	c2.Advance(2 * time.Minute)
	if got := changes.Load(); got != first+1 {
		t.Fatalf("successful retry should emit one OnChange: %d -> %d", first, got)
	}
}

// TestScheduledResultFromSupersededOccurrenceIgnored covers review-r3 S3: a
// scheduled delivery result arriving after Load replaced the reminder with
// the same ID does not pollute the new occurrence.
func TestScheduledResultFromSupersededOccurrenceIgnored(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	s1.Start()
	rem, _ := s1.Create(CreateInput{Body: "喝水", InMinutes: intPtr(1)})
	s1.Close()

	// Restart with a slightly later clock; the old scheduled occurrence fires
	// (and is consumed), then the file is replaced with the same ID but a new
	// schedule and Load() runs before the result could apply.
	c2 := newFakeClock(base.Add(30 * time.Second))
	// Hold the delivery result until after the Load.
	var release chan struct{} = make(chan struct{})
	var svc *ReminderService
	h := hostFuncNotify(func(n Notification) error {
		if svc != nil {
			_ = os.WriteFile(path, []byte(`[{"id":"`+rem.ID+`","body":"新喝水","at":"2026-12-25T12:10:00Z","repeat":"once","enabled":true,"createdAt":"2026-12-25T12:00:00Z"}]`), 0600)
			_ = svc.Load()
		}
		<-release
		return errors.New("old failure")
	})
	svc = NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "skip"})
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start()
	defer svc.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c2.Advance(30 * time.Second) // 12:01:00 -> old reminder fires
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	<-done
	got, ok := svc.Get(rem.ID)
	if !ok {
		t.Fatal("new reminder missing")
	}
	if got.Body != "新喝水" || !got.Enabled {
		t.Fatalf("old result polluted the reloaded reminder: %+v", got)
	}
	if got.DeliveryStatus != "" || got.LastFiredAt != "" {
		t.Fatalf("old result must not be recorded on the new occurrence: %+v", got)
	}
}

// TestOnDeliveryFailedSignalIsContentFree covers review-r3 S4: when a consumed
// one-time reminder fails to notify (or a missed occurrence is skipped), the
// service emits a content-free failure signal carrying only the reminder ID
// (used by the shell to show a generic toast).
func TestOnDeliveryFailedSignalIsContentFree(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	rem, _ := s1.Create(CreateInput{Body: "私密内容", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	c2 := newFakeClock(base.Add(2 * time.Minute))
	h := &fakeHost{notifyErr: errors.New("denied")}
	var mu sync.Mutex
	var failedIDs []string
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce",
		OnDeliveryFailed: func(id string) {
			mu.Lock()
			failedIDs = append(failedIDs, id)
			mu.Unlock()
		}})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	// Intermediate retry failures are not "final" failures: no signal yet.
	if len(failedIDs) != 0 {
		t.Fatalf("intermediate retry failure must not signal yet: %v", failedIDs)
	}
	// The retry budget / window expires: one failure signal for the skipped
	// occurrence, carrying only the ID.
	c2.Advance(5 * time.Minute)
	mu.Lock()
	defer mu.Unlock()
	if len(failedIDs) != 1 || failedIDs[0] != rem.ID {
		t.Fatalf("expected one failure signal for %s, got %v", rem.ID, failedIDs)
	}
}

// TestReconcileEnabledReadsLatestState covers review-r4 B1: ReconcileEnabled
// takes no boolean; it re-reads the master switch itself, so a stale
// notification order cannot stop the timer for a switch that is actually on.
func TestReconcileEnabledReadsLatestState(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	rem, _ := s1.Create(CreateInput{Body: "喝水", At: base.Add(time.Minute).Format(time.RFC3339)})
	s1.Close()

	var enabled atomic.Bool
	enabled.Store(true)
	c2 := newFakeClock(base.Add(2 * time.Minute))
	h := &fakeHost{notifyErr: errors.New("down")}
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Enabled: enabled.Load, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	// Switch off, then on again, then a stale "off" notification arrives late
	// — ReconcileEnabled re-reads the (now on) state and keeps the timer armed.
	enabled.Store(false)
	s2.ReconcileEnabled()
	enabled.Store(true)
	s2.ReconcileEnabled()
	s2.ReconcileEnabled()
	c2.Advance(30 * time.Second)
	got, _ := s2.Get(rem.ID)
	if !got.Enabled {
		t.Fatalf("reminder must stay pending after a re-enabled switch: %+v", got)
	}
	s2.mu.Lock()
	timer := s2.retryTimer != nil
	s2.mu.Unlock()
	if !timer {
		t.Fatal("retry timer must stay armed for an enabled switch")
	}
}

// TestCloseStopsDeliveryAndPersistence covers review-r4 B2: Close is the
// delivery lifecycle boundary — queued deliveries are dropped and a result
// arriving after Close does not mutate or persist the reminder file.
func TestCloseStopsDeliveryAndPersistence(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	_, _ = s1.Create(CreateInput{Body: "A", At: base.Add(time.Minute).Format(time.RFC3339)})
	_, _ = s1.Create(CreateInput{Body: "B", At: base.Add(time.Minute).Add(time.Second).Format(time.RFC3339)})
	s1.Close()
	before, _ := os.ReadFile(path)

	c2 := newFakeClock(base.Add(2 * time.Minute))
	var svc *ReminderService
	var calls int
	h := hostFuncNotify(func(n Notification) error {
		calls++
		// Close while the first delivery is in progress.
		svc.Close()
		return nil
	})
	svc = NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start()
	if calls != 1 {
		t.Fatalf("Close during the batch must stop the remaining delivery: calls=%d", calls)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatalf("a result after Close must not persist the reminder file:\nbefore=%s\nafter=%s", before, after)
	}
}

// TestQueuedCatchUpRechecksDeadline covers review-r4 S1: a catch-up queued in
// a batch whose window expires while an earlier delivery is blocking is
// skipped, not sent.
func TestQueuedCatchUpRechecksDeadline(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	// A at base+1m (window ends base+6m); B at base+1m+59s (window ends base+6m59s).
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	_, _ = s1.Create(CreateInput{Body: "A", At: base.Add(time.Minute).Format(time.RFC3339)})
	_, _ = s1.Create(CreateInput{Body: "B", At: base.Add(time.Minute + 59*time.Second).Format(time.RFC3339)})
	s1.Close()

	// Restart at base+5m59s: both are in window (A ends at +6m, B at +6m59s).
	c2 := newFakeClock(base.Add(5*time.Minute + 59*time.Second))
	var svc *ReminderService
	var sent []string
	h := hostFuncNotify(func(n Notification) error {
		sent = append(sent, n.Body)
		// A slow first delivery: advancing 2 minutes blows BOTH windows (A's
		// ends at +6m, B's at +6m59s; the clock is now +7m59s), so the queued
		// catch-up for the other reminder must be re-checked and skipped.
		c2.Advance(2 * time.Minute)
		return nil
	})
	svc = NewReminderService(ReminderOptions{Host: h, Path: path, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start()
	defer svc.Close()
	if len(sent) != 1 {
		t.Fatalf("the queued catch-up whose window expired during the batch must be skipped: sent=%v", sent)
	}
}

// TestScheduledRepeatedFailureStillNotifies covers review-r4 S4: each daily
// occurrence is a separate event; the same failure on the next day still emits
// an invalidation and a failure signal.
func TestScheduledRepeatedFailureStillNotifies(t *testing.T) {
	base := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	h := &fakeHost{notifyErr: errors.New("denied")}
	var changes, failed atomic.Int32
	svc := NewReminderService(ReminderOptions{
		Host:             h,
		Path:             filepath.Join(t.TempDir(), "r.json"),
		Now:              clock.Now,
		After:            clock.After,
		OnChange:         func() { changes.Add(1) },
		OnDeliveryFailed: func(string) { failed.Add(1) },
	})
	defer svc.Close()
	svc.Start()
	if _, err := svc.Create(CreateInput{Body: "早报", Time: "09:30", Repeat: "daily"}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(24 * time.Hour)
	c1 := changes.Load()
	f1 := failed.Load()
	clock.Advance(24 * time.Hour)
	if failed.Load() != f1+1 {
		t.Fatalf("second occurrence's identical failure must still signal: %d -> %d", f1, failed.Load())
	}
	if changes.Load() != c1+1 {
		t.Fatalf("second occurrence must still emit OnChange: %d -> %d", c1, changes.Load())
	}
}

// TestOnceTitleEditKeepsInFlightResult covers review-r5 S1: a once reminder is
// consumed (Enabled=false) when it fires, then its notification is in flight.
// Editing only the title/body during that delivery must NOT invalidate the
// occurrence — the valid delivery result is still recorded and a failure is
// still signalled. An explicit disable does invalidate it.
func TestOnceTitleEditKeepsInFlightResult(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	var svc *ReminderService
	var changes, failed atomic.Int32
	h := hostFuncNotify(func(n Notification) error {
		// The once reminder is already consumed at this point; the user edits
		// only the title while the notification is being shown.
		if _, err := svc.Update(n.ID[len("amadeus:reminder:"):], ReminderPatch{Title: strPtr("改标题")}); err != nil {
			t.Errorf("title edit during delivery: %v", err)
		}
		return errors.New("denied")
	})
	svc = NewReminderService(ReminderOptions{
		Host:             h,
		Path:             filepath.Join(t.TempDir(), "r.json"),
		Now:              clock.Now,
		After:            clock.After,
		OnChange:         func() { changes.Add(1) },
		OnDeliveryFailed: func(string) { failed.Add(1) },
	})
	defer svc.Close()
	svc.Start()
	rem, err := svc.Create(CreateInput{Body: "喝水", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	got, _ := svc.Get(rem.ID)
	if got.Title != "改标题" {
		t.Fatalf("title edit lost: %+v", got)
	}
	if got.DeliveryStatus != "failed" || got.DeliveryError != "denied" {
		t.Fatalf("a title-only edit must keep the in-flight result: %+v", got)
	}
	if failed.Load() != 1 {
		t.Fatalf("the failed delivery must still be signalled: failed=%d", failed.Load())
	}
	if changes.Load() < 2 {
		t.Fatalf("expected change events for the edit and the result: %d", changes.Load())
	}

	// Control: a once reminder re-scheduled to the future during its delivery
	// gets a fresh occurrence, so the in-flight result of the old one is
	// discarded.
	clock2 := newFakeClock(base)
	var svc2 *ReminderService
	var failed2 atomic.Int32
	h2 := hostFuncNotify(func(n Notification) error {
		id := n.ID[len("amadeus:reminder:"):]
		if _, err := svc2.Update(id, ReminderPatch{Enabled: boolPtr(true), At: strPtr(base.Add(10 * time.Minute).Format(time.RFC3339))}); err != nil {
			t.Errorf("reschedule during delivery: %v", err)
		}
		return errors.New("denied")
	})
	svc2 = NewReminderService(ReminderOptions{Host: h2, Path: filepath.Join(t.TempDir(), "r.json"), Now: clock2.Now, After: clock2.After,
		OnDeliveryFailed: func(string) { failed2.Add(1) }})
	defer svc2.Close()
	svc2.Start()
	rem2, err := svc2.Create(CreateInput{Body: "喝水", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	clock2.Advance(time.Minute)
	got2, _ := svc2.Get(rem2.ID)
	if !got2.Enabled || got2.DeliveryStatus != "" || got2.DeliveryError != "" {
		t.Fatalf("re-enabling with a new time must invalidate the in-flight result: %+v", got2)
	}
	if failed2.Load() != 0 {
		t.Fatalf("superseded occurrence must not signal failure: failed=%d", failed2.Load())
	}

	// Control 2 (review-r6 S1): an EXPLICIT disable of the already-consumed
	// once (Enabled=false sent by the user while the notification is in
	// flight) invalidates the occurrence: the late result is discarded and no
	// failure signal is emitted.
	clock3 := newFakeClock(base)
	var svc3 *ReminderService
	var failed3 atomic.Int32
	h3 := hostFuncNotify(func(n Notification) error {
		id := n.ID[len("amadeus:reminder:"):]
		if _, err := svc3.Update(id, ReminderPatch{Enabled: boolPtr(false)}); err != nil {
			t.Errorf("explicit disable during delivery: %v", err)
		}
		return errors.New("denied")
	})
	svc3 = NewReminderService(ReminderOptions{Host: h3, Path: filepath.Join(t.TempDir(), "r.json"), Now: clock3.Now, After: clock3.After,
		OnDeliveryFailed: func(string) { failed3.Add(1) }})
	defer svc3.Close()
	svc3.Start()
	rem3, err := svc3.Create(CreateInput{Body: "喝水", InMinutes: intPtr(1)})
	if err != nil {
		t.Fatal(err)
	}
	clock3.Advance(time.Minute)
	got3, _ := svc3.Get(rem3.ID)
	if got3.DeliveryStatus != "" || got3.DeliveryError != "" {
		t.Fatalf("an explicit disable of the consumed once must invalidate its in-flight result: %+v", got3)
	}
	if failed3.Load() != 0 {
		t.Fatalf("an explicitly disabled occurrence must not signal failure: failed=%d", failed3.Load())
	}
}

// TestRunningLoadOverdueDailyResumes covers review-r5 S2: a hot reload (Load on
// a started service) reconciles the new list like Start — an overdue daily is
// advanced to its next occurrence and fires again (the overdue weekly case is
// covered by TestRunningLoadOverdueWeeklyResumes below).
func TestRunningLoadOverdueDailyResumes(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	path := filepath.Join(dir, "reminders.json")
	clock := newFakeClock(base)
	h := &fakeHost{}
	var failed atomic.Int32
	svc := NewReminderService(ReminderOptions{
		Host:             h,
		Path:             path,
		Now:              clock.Now,
		After:            clock.After,
		OnDeliveryFailed: func(string) { failed.Add(1) },
	})
	svc.Start()
	defer svc.Close()
	// Load a list whose daily entry is already one minute overdue.
	seed := `[{"id":"d1","title":"早报","body":"早报","at":"2026-12-25T11:59:00Z","repeat":"daily","enabled":true,"createdAt":"2026-12-24T12:00:00Z"}]`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	got, ok := svc.Get("d1")
	if !ok || !got.Enabled {
		t.Fatalf("overdue daily must stay enabled after reload: %+v", got)
	}
	wantAt := base.Add(23*time.Hour + 59*time.Minute).Format(time.RFC3339) // 2026-12-26T11:59:00Z
	if got.At != wantAt || got.NextAt != wantAt {
		t.Fatalf("overdue daily must advance to %s on reload, got at=%s nextAt=%s", wantAt, got.At, got.NextAt)
	}
	clock.Advance(24 * time.Hour)
	if n := len(h.list()); n != 1 {
		t.Fatalf("reloaded daily must fire at its next occurrence: calls=%d", n)
	}
	if after, _ := svc.Get("d1"); after.DeliveryStatus != "delivered" {
		t.Fatalf("reloaded daily delivery not recorded: %+v", after)
	}
	if failed.Load() != 0 {
		t.Fatalf("successful reload delivery must not signal failure: %d", failed.Load())
	}
}

// TestRunningLoadOverdueWeeklyResumes covers the weekly half of review-r5 S2:
// an overdue weekly reminder reloaded on a running service advances to its
// next matching weekday and fires there.
func TestRunningLoadOverdueWeeklyResumes(t *testing.T) {
	// 2026-12-25 is a Friday (ISO 5).
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	path := filepath.Join(dir, "reminders.json")
	clock := newFakeClock(base)
	h := &fakeHost{}
	svc := NewReminderService(ReminderOptions{Host: h, Path: path, Now: clock.Now, After: clock.After})
	svc.Start()
	defer svc.Close()
	// Weekly on Monday 09:00, last occurrence 2026-12-21 (Monday) — overdue.
	seed := `[{"id":"w1","title":"周报","body":"周报","at":"2026-12-21T09:00:00Z","repeat":"weekly","weekday":1,"enabled":true,"createdAt":"2026-12-14T09:00:00Z"}]`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	got, ok := svc.Get("w1")
	if !ok || !got.Enabled {
		t.Fatalf("overdue weekly must stay enabled after reload: %+v", got)
	}
	wantAt := "2026-12-28T09:00:00Z" // next Monday
	if got.At != wantAt || got.NextAt != wantAt {
		t.Fatalf("overdue weekly must advance to %s on reload, got at=%s nextAt=%s", wantAt, got.At, got.NextAt)
	}
	clock.Advance(time.Hour)
	if n := len(h.list()); n != 0 {
		t.Fatalf("weekly must not be caught up: calls=%d", n)
	}
	clock.Advance(3*24*time.Hour + 2*time.Hour) // 2026-12-28T15:00Z
	if n := len(h.list()); n != 1 {
		t.Fatalf("reloaded weekly must fire at its next occurrence: calls=%d", n)
	}
	if after, _ := svc.Get("w1"); after.DeliveryStatus != "delivered" || !strings.HasPrefix(after.At, "2027-01-04") {
		t.Fatalf("weekly firing must record delivery and advance a week: %+v", after)
	}
}

// TestCRUDRefusedAfterClose covers review-r5 S3: Close ends the service
// lifecycle — explicit Create/Update/Delete afterwards are refused with
// ErrClosed and the persistence file is left byte-identical.
func TestCRUDRefusedAfterClose(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	path := filepath.Join(t.TempDir(), "reminders.json")
	h := &fakeHost{}
	svc := NewReminderService(ReminderOptions{Host: h, Path: path, Now: clock.Now, After: clock.After})
	svc.Start()
	rem, err := svc.Create(CreateInput{Body: "A", InMinutes: intPtr(5)})
	if err != nil {
		t.Fatal(err)
	}
	svc.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(CreateInput{Body: "B", InMinutes: intPtr(5)}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Create after Close must be refused: %v", err)
	}
	if _, err := svc.Update(rem.ID, ReminderPatch{Title: strPtr("X")}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Update after Close must be refused: %v", err)
	}
	if err := svc.Delete(rem.ID); !errors.Is(err, ErrClosed) {
		t.Fatalf("Delete after Close must be refused: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("a closed service must not rewrite the persistence file:\nbefore=%s\nafter=%s", before, after)
	}
}

// TestMixedStartChangeEventNotAfterClose covers review-r5 S3: a Start batch
// that both advances a daily and catches up a once whose notification closes
// the service must not emit the pre-committed OnChange event after Close.
func TestMixedStartChangeEventNotAfterClose(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	seed := `[
		{"id":"daily","title":"早报","body":"早报","at":"2026-12-25T11:58:00Z","repeat":"daily","enabled":true,"createdAt":"2026-12-24T12:00:00Z"},
		{"id":"once","title":"喝水","body":"喝水","at":"2026-12-25T11:59:00Z","repeat":"once","enabled":true,"createdAt":"2026-12-25T11:00:00Z"}
	]`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(base)
	var svc *ReminderService
	var mu sync.Mutex
	closed := false // set INSIDE the Notify callback, right after Close returns
	onceNotified := false
	changesAfterClose := 0
	h := hostFuncNotify(func(n Notification) error {
		if n.ID == "amadeus:reminder:once" {
			svc.Close()
			mu.Lock()
			closed = true
			onceNotified = true
			mu.Unlock()
		}
		return nil
	})
	svc = NewReminderService(ReminderOptions{
		Host:  h,
		Path:  path,
		Now:   clock.Now,
		After: clock.After,
		OnChange: func() {
			mu.Lock()
			if closed {
				changesAfterClose++
			}
			mu.Unlock()
		},
	})
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start() // OnChange of the old code is emitted here, AFTER the Notify closed the service
	mu.Lock()
	defer mu.Unlock()
	if !onceNotified {
		t.Fatal("the mixed Start must have caught up the once reminder (Close must have run)")
	}
	if changesAfterClose != 0 {
		t.Fatalf("Start must not emit OnChange after Close: %d", changesAfterClose)
	}
}

// TestTruncateErrKeepsValidUTF8 covers review-r5 N1: the recorded error is cut
// to at most 300 bytes on a UTF-8 boundary.
func TestTruncateErrKeepsValidUTF8(t *testing.T) {
	for _, prefix := range []int{0, 1, 2} {
		msg := strings.Repeat("a", prefix) + strings.Repeat("中文错误信息", 60)
		got := truncateErr(msg)
		if len(got) > 300 {
			t.Fatalf("prefix %d: truncated error is %d bytes", prefix, len(got))
		}
		if !utf8.ValidString(got) {
			t.Fatalf("prefix %d: truncated error is not valid UTF-8: %q", prefix, got[len(got)-6:])
		}
		if len(got) < 297 {
			t.Fatalf("prefix %d: truncated error too short: %d", prefix, len(got))
		}
	}
	if got := truncateErr("短错误"); got != "短错误" {
		t.Fatalf("short error must be unchanged: %q", got)
	}
}

// TestMissedBatchKeepsRetryBudgetAcrossPause covers review-r5 S4: two missed
// one-time reminders in the same retry batch, paused by the reminders master
// switch between the first failure and the next retry, each keep their own
// retry budget afterwards. The real attempt count and spacing are asserted:
// first attempt at Start, next attempt 30s later (retrySchedule[0]), next 2m
// later (retrySchedule[1], clipped to the 5-minute window), then the window
// ends the occurrence.
func TestMissedBatchKeepsRetryBudgetAcrossPause(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	if _, err := s1.Create(CreateInput{Body: "A", At: base.Add(time.Minute).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Create(CreateInput{Body: "B", At: base.Add(time.Minute + 10*time.Second).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	s1.Close()

	var enabled atomic.Bool
	enabled.Store(true)
	c2 := newFakeClock(base.Add(2 * time.Minute)) // both missed, inside their 5-minute windows
	var mu sync.Mutex
	calls := map[string][]time.Time{}
	h := hostFuncNotify(func(n Notification) error {
		mu.Lock()
		calls[n.Body] = append(calls[n.Body], c2.Now())
		mu.Unlock()
		return errors.New("down")
	})
	s2 := NewReminderService(ReminderOptions{Host: h, Path: path, Enabled: enabled.Load, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	count := func(body string) int {
		mu.Lock()
		defer mu.Unlock()
		return len(calls[body])
	}
	at := func(body string, i int) time.Time {
		mu.Lock()
		defer mu.Unlock()
		return calls[body][i]
	}
	// Both were attempted once by Start (at +2m).
	for _, body := range []string{"A", "B"} {
		if n := count(body); n != 1 {
			t.Fatalf("%s: first attempt at Start expected, got %d", body, n)
		}
	}
	// Pause the scheduler right after the first failures, then resume: the
	// pending entries must still be there with their whole budget (the pause
	// does not consume an attempt).
	enabled.Store(false)
	s2.ReconcileEnabled()
	enabled.Store(true)
	s2.ReconcileEnabled()
	// 30s later: each entry retries once (retrySchedule[0]).
	c2.Advance(30 * time.Second)
	for _, body := range []string{"A", "B"} {
		if n := count(body); n != 2 {
			t.Fatalf("%s: retry 30s after the first failure expected, got %d attempts", body, n)
		}
	}
	// The next retry comes 2m after the second failure (retrySchedule[1]).
	c2.Advance(119 * time.Second)
	for _, body := range []string{"A", "B"} {
		if n := count(body); n != 2 {
			t.Fatalf("%s: a third attempt arrived before 2m: %d", body, n)
		}
	}
	c2.Advance(time.Second)
	for _, body := range []string{"A", "B"} {
		if n := count(body); n != 3 {
			t.Fatalf("%s: retry 2m after the second failure expected, got %d attempts", body, n)
		}
		if d := at(body, 2).Sub(at(body, 1)); d != 2*time.Minute {
			t.Fatalf("%s: retry spacing = %s, want 2m", body, d)
		}
		if d := at(body, 1).Sub(at(body, 0)); d != 30*time.Second {
			t.Fatalf("%s: first retry spacing = %s, want 30s", body, d)
		}
	}
	// After the third failure the next retry (retrySchedule[2] = 5m) is
	// clipped to the remaining window: the retry timer fires right at the
	// window end and skips both occurrences (no Notify is attempted).
	c2.Advance(10 * time.Minute)
	for _, body := range []string{"A", "B"} {
		if n := count(body); n != 3 {
			t.Fatalf("%s: no attempt after the window expired, got %d", body, n)
		}
	}
	gotA, _ := s2.Get(mustIDByBody(t, s2, "A"))
	gotB, _ := s2.Get(mustIDByBody(t, s2, "B"))
	if gotA.Enabled || gotB.Enabled || gotA.DeliveryStatus != "failed" || gotB.DeliveryStatus != "failed" {
		t.Fatalf("both occurrences must settle as failed after the window: A=%+v B=%+v", gotA, gotB)
	}
	if !strings.Contains(gotA.DeliveryError, "window expired") || !strings.Contains(gotB.DeliveryError, "window expired") {
		t.Fatalf("both settled errors must record the expired window: A=%q B=%q", gotA.DeliveryError, gotB.DeliveryError)
	}
}

func mustIDByBody(t *testing.T, svc *ReminderService, body string) string {
	t.Helper()
	for _, r := range svc.List() {
		if r.Body == body {
			return r.ID
		}
	}
	t.Fatalf("no reminder with body %q", body)
	return ""
}

// TestMissedBatchMidDeliveryPauseKeepsBudget covers the original review-r6 S6
// interleaving: two missed one-time reminders A (12:01) and B (12:01:30) are
// collected in ONE retry batch at 12:02:30; the first one delivered switches
// the reminders master switch OFF (pausing the batch before the second
// delivery is attempted), the switch is then turned back ON. Merely
// collected-but-not-delivered work must not consume an attempt: the paused
// entry still has one recorded attempt and retries on its own 30s/2m
// schedule afterwards, so each reminder is actually delivered exactly three
// times before its window ends (30s retry, 2m retry clipped to the window).
func TestMissedBatchMidDeliveryPauseKeepsBudget(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	c1 := newFakeClock(base)
	s1 := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: c1.Now, After: c1.After})
	aRem, err := s1.Create(CreateInput{Body: "A", At: base.Add(time.Minute).Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	bRem, err := s1.Create(CreateInput{Body: "B", At: base.Add(time.Minute + 30*time.Second).Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()

	var enabled atomic.Bool
	enabled.Store(true)
	c2 := newFakeClock(base.Add(2 * time.Minute)) // A due 12:06, B due 12:06:30
	var mu sync.Mutex
	attempts := map[string][]time.Time{}
	paused := false
	var s2 *ReminderService
	h := hostFuncNotify(func(n Notification) error {
		mu.Lock()
		defer mu.Unlock()
		attempts[n.Body] = append(attempts[n.Body], c2.Now())
		// On the third overall attempt (the first delivery of the 12:02:30
		// retry batch), pause the scheduler: the other collected entry must
		// not be delivered and no entry may lose budget.
		total := len(attempts["A"]) + len(attempts["B"])
		if total == 3 && !paused {
			paused = true
			enabled.Store(false)
			s2.ReconcileEnabled()
		}
		return errors.New("down")
	})
	s2 = NewReminderService(ReminderOptions{Host: h, Path: path, Enabled: enabled.Load, Now: c2.Now, After: c2.After, MissedPolicy: "fireOnce"})
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	s2.Start()
	defer s2.Close()
	mu.Lock()
	startCalls := len(attempts["A"]) + len(attempts["B"])
	mu.Unlock()
	if startCalls != 2 {
		t.Fatalf("Start must attempt both missed reminders once: %d", startCalls)
	}
	// Advance to the retry batch: its first delivery pauses the switch.
	c2.Advance(30 * time.Second)
	mu.Lock()
	callsWhilePaused := len(attempts["A"]) + len(attempts["B"])
	mu.Unlock()
	if callsWhilePaused != 3 {
		t.Fatalf("a paused batch must stop after the first delivery: calls=%d", callsWhilePaused)
	}
	// The paused (collected, not delivered) entry still has exactly ONE
	// recorded attempt; the completed one has two. Sum = 3.
	attA, _, okA := s2.PendingState(aRem.ID)
	attB, _, okB := s2.PendingState(bRem.ID)
	if !okA || !okB || attA+attB != 3 {
		t.Fatalf("attempts must not be consumed by the pause: A=%d B=%d", attA, attB)
	}
	pausedID, pausedAttempts := aRem.ID, attA
	if attB < attA {
		pausedID, pausedAttempts = bRem.ID, attB
	}
	if pausedAttempts != 1 {
		t.Fatalf("the paused entry must keep its single attempt: %s=%d", pausedID, pausedAttempts)
	}
	s2.mu.Lock()
	inflight := 0
	for _, pm := range s2.pendingMissed {
		if pm.inFlight {
			inflight++
		}
	}
	timer := s2.retryTimer != nil
	s2.mu.Unlock()
	if inflight != 0 || timer {
		t.Fatalf("paused entries must be idle with no retry timer: inflight=%d timer=%v", inflight, timer)
	}
	// Resume: the paused entry retries on its own schedule (its retry is
	// overdue, so it runs immediately); no attempt was lost to the pause.
	enabled.Store(true)
	s2.ReconcileEnabled()
	c2.Advance(time.Second)
	mu.Lock()
	afterResume := len(attempts["A"]) + len(attempts["B"])
	mu.Unlock()
	if afterResume != 4 {
		t.Fatalf("the paused collected entry must retry after resume: calls=%d", afterResume)
	}
	// Each reminder is actually delivered exactly three times in total
	// (ttl budget: 30s retry, then the 2m retry clipped to the window).
	c2.Advance(10 * time.Minute)
	for _, body := range []string{"A", "B"} {
		mu.Lock()
		n := len(attempts[body])
		mu.Unlock()
		if n != 3 {
			t.Fatalf("%s must be attempted exactly 3 times (attempt 1 + 30s retry + 2m retry): %d", body, n)
		}
	}
	for _, id := range []string{aRem.ID, bRem.ID} {
		got, _ := s2.Get(id)
		if got.Enabled {
			t.Fatalf("occurrence must settle after the window: %+v", got)
		}
	}
}

// TestRunningLoadConcurrentCreateKeepsNewReminder covers review-r6/r7 B1/S1:
// the reload reads and validates the file (a snapshot WITHOUT the new
// reminder), then a Create commits (persist generation advances), then the
// reload tries to commit — it must discard its stale read and retry (reading
// the file the Create wrote), so the committed reminder survives in memory and
// on disk. The barrier is the afterLoadRead hook (after the read + identity
// check, before the commit lock) and fires once; the test asserts that the
// reload really retried and that the disk journal contains the write.
func TestRunningLoadConcurrentCreateKeepsNewReminder(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	path := filepath.Join(dir, "reminders.json")
	// An already-overdue daily on disk makes the reload reconcile+persist (the
	// path that used to overwrite concurrent writes). The reload is the FIRST
	// load of this service, so the overdue daily has not been advanced yet.
	seed := `[{"id":"d1","title":"早报","body":"早报","at":"2026-12-25T11:59:00Z","repeat":"daily","enabled":true,"createdAt":"2026-12-24T12:00:00Z"}]`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(base)
	svc := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: clock.Now, After: clock.After})
	defer svc.Close()
	svc.Start()

	var hookCalls, readCalls atomic.Int32
	var createErr error
	var createdID string
	var hookOnce sync.Once
	hookDone := make(chan struct{})
	svc.SetAfterLoadCapture(func() {
		readCalls.Add(1)
	})
	svc.SetAfterLoadRead(func() {
		hookCalls.Add(1)
		hookOnce.Do(func() {
			// The reload has read and validated the OLD file; commit a Create
			// now: its write must not be overwritten by the reload's stale
			// snapshot.
			created, err := svc.Create(CreateInput{Body: "新提醒", InMinutes: intPtr(30)})
			if err != nil {
				createErr = err
			} else {
				createdID = created.ID
			}
			close(hookDone)
		})
	})
	loadErr := make(chan error, 1)
	go func() { loadErr <- svc.Load() }()
	select {
	case err := <-loadErr:
		if err != nil {
			t.Fatalf("reload concurrent with the write: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load did not finish")
	}
	<-hookDone
	svc.SetAfterLoadCapture(nil)
	svc.SetAfterLoadRead(nil)
	if createErr != nil {
		t.Fatalf("concurrent create: %v", createErr)
	}
	if readCalls.Load() < 2 {
		t.Fatalf("the reload must retry after the concurrent write (reads=%d)", readCalls.Load())
	}
	if hookCalls.Load() != 2 {
		t.Fatalf("expected the read barrier on both attempts: %d", hookCalls.Load())
	}
	got, ok := svc.Get(createdID)
	if !ok || got.Body != "新提醒" {
		t.Fatalf("the committed reminder must survive the reload in memory: %+v (ok=%v)", got, ok)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), createdID) || !strings.Contains(string(raw), "新提醒") {
		t.Fatalf("the committed reminder must survive the reload on disk:\n%s", raw)
	}
	// The Create won (last committed write): its list replaced the file, so
	// the reload's retry re-read a file without the daily. The point of this
	// test is the converse — the stale read must NOT overwrite the Create.
	if _, okDaily := svc.Get("d1"); okDaily {
		t.Fatalf("the Create's list replaced d1 (write-wins): %+v", raw)
	}
}

// TestRunningLoadInFlightMissedIsNotSentAgain covers review-r7 S2: a hot reload
// while a missed one-time reminder's catch-up delivery is in flight (Notify
// not yet returned) must keep that pending occurrence — the same reminder is
// NOT sent a second time, and the retry budget survives a reload while a
// failed missed reminder is waiting for its next retry. The reload completes
// while Notify is still blocked (no sleeps: the test waits for loadDone
// first), and the file spells the same instant with a different RFC3339 form
// (+00:00 instead of Z) — an equivalent instant must keep the pending entry.
func TestRunningLoadInFlightMissedIsNotSentAgain(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	seed := `[{"id":"r-once","title":"喝水","body":"喝水","at":"2026-12-25T11:59:00Z","repeat":"once","enabled":true,"createdAt":"2026-12-25T11:00:00Z"}]`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(base)
	var svc *ReminderService
	var mu sync.Mutex
	calls := 0
	inNotify := make(chan struct{})
	release := make(chan struct{})
	h := hostFuncNotify(func(n Notification) error {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			close(inNotify)
			<-release
		}
		return errors.New("down")
	})
	svc = NewReminderService(ReminderOptions{Host: h, Path: path, Now: clock.Now, After: clock.After, MissedPolicy: "fireOnce"})
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		svc.Start()
	}()
	defer svc.Close()
	<-inNotify
	// The catch-up delivery is in flight; reload the file with the SAME
	// instant written in an equivalent RFC3339 form.
	equiv := strings.Replace(seed, `2026-12-25T11:59:00Z`, `2026-12-25T11:59:00+00:00`, 1)
	if err := os.WriteFile(path, []byte(equiv), 0600); err != nil {
		t.Fatal(err)
	}
	loadDone := make(chan struct{})
	go func() {
		defer close(loadDone)
		if err := svc.Load(); err != nil {
			t.Errorf("reload while the catch-up is in flight: %v", err)
		}
	}()
	// The reload must complete while Notify is STILL blocked: wait for it first.
	select {
	case <-loadDone:
	case <-time.After(2 * time.Second):
		t.Fatal("reload did not complete while the catch-up delivery was in flight")
	}
	close(release)
	<-startDone
	mu.Lock()
	after := calls
	mu.Unlock()
	if after != 1 {
		t.Fatalf("the same in-flight missed occurrence must not be sent twice by a reload: calls=%d", after)
	}
	got, _ := svc.Get("r-once")
	if got.DeliveryStatus != "failed" || !got.Enabled {
		t.Fatalf("the first result must still land on the kept pending occurrence: %+v", got)
	}
	// The pending entry survived the reload with its first attempt counted:
	// the next retry comes after retrySchedule[0] = 30s.
	clock.Advance(29 * time.Second)
	mu.Lock()
	before30 := calls
	mu.Unlock()
	if before30 != 1 {
		t.Fatalf("no retry before 30s: calls=%d", before30)
	}
	clock.Advance(time.Second)
	mu.Lock()
	at30 := calls
	mu.Unlock()
	if at30 != 2 {
		t.Fatalf("the retry budget must survive the reload (retry at +30s): calls=%d", at30)
	}
}

// TestRunningLoadPreservesFailedPendingAttempts covers review-r7 S2: a missed
// reminder that failed once and is waiting for its retry re-loads the same
// file (with changed title text, same instant): it must NOT be sent again
// immediately, keeps its attempts, and its next retry still fires after the
// remaining part of the 2m schedule.
func TestRunningLoadPreservesFailedPendingAttempts(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	seed := `[{"id":"r-once","title":"喝水","body":"喝水","at":"2026-12-25T11:59:00Z","repeat":"once","enabled":true,"createdAt":"2026-12-25T11:00:00Z"}]`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(base)
	h := &fakeHost{notifyErr: errors.New("down")}
	svc := NewReminderService(ReminderOptions{Host: h, Path: path, Now: clock.Now, After: clock.After, MissedPolicy: "fireOnce"})
	if err := svc.Load(); err != nil {
		t.Fatal(err)
	}
	svc.Start()
	defer svc.Close()
	if n := len(h.list()); n != 1 {
		t.Fatalf("first delivery must be attempted: %d", n)
	}
	// Wait 15s into the 30s retry wait, then reload with a title edit.
	clock.Advance(15 * time.Second)
	edited := `[{"id":"r-once","title":"改过标题","body":"喝水","at":"2026-12-25T11:59:00Z","repeat":"once","enabled":true,"createdAt":"2026-12-25T11:00:00Z"}]`
	if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(); err != nil {
		t.Fatalf("reload while waiting for the retry: %v", err)
	}
	if n := len(h.list()); n != 1 {
		t.Fatalf("a reload while a retry is pending must not send again: calls=%d", n)
	}
	if att, _, ok := svc.PendingState("r-once"); !ok || att != 1 {
		t.Fatalf("the attempt count must survive the reload: attempts=%d ok=%v", att, ok)
	}
	// The retry still comes at the original +30s (15s from now).
	clock.Advance(14 * time.Second)
	if n := len(h.list()); n != 1 {
		t.Fatalf("the retry must not fire early: calls=%d", n)
	}
	clock.Advance(time.Second)
	if n := len(h.list()); n != 2 {
		t.Fatalf("the retry must fire at the original +30s: calls=%d", n)
	}
	got, _ := svc.Get("r-once")
	if got.Title != "改过标题" {
		t.Fatalf("the reloaded content must be used: %+v", got)
	}
}

// TestFirstLoadConflictKeepsStorageLocked covers review-r7 B1: when the first
// Load exhausts its retries the service has no trustworthy snapshot of the
// file, and every write must be refused until a later Load succeeds — a
// Create must never replace the user's unread reminders with an empty list.
func TestFirstLoadConflictKeepsStorageLocked(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "reminders.json")
	seed := `[{"id":"r-keep","title":"旧提醒","body":"喝水","at":"2026-12-25T11:59:00Z","repeat":"once","enabled":true,"createdAt":"2026-12-25T11:00:00Z"}]`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock(base)
	svc := NewReminderService(ReminderOptions{Host: &fakeHost{}, Path: path, Now: clock.Now, After: clock.After})
	defer svc.Close()
	// Force every speculative read of the first Load to conflict: a concurrent
	// write commits in each attempt (persistGen advances).
	var conflicts atomic.Int32
	svc.SetAfterLoadCapture(func() {
		clock.Advance(time.Second)
		// A timer-less write: persistLocked fails while the store is not
		// ready, so the conflict is produced by a manual gen bump instead.
		svc.mu.Lock()
		svc.persistGen++
		svc.mu.Unlock()
		conflicts.Add(1)
	})
	err := svc.Load()
	svc.SetAfterLoadCapture(nil)
	if !errors.Is(err, errLoadSuperseded) {
		t.Fatalf("first Load must fail with errLoadSuperseded after conflicts: %v", err)
	}
	if conflicts.Load() != 3 {
		t.Fatalf("expected 3 bounded read attempts, got %d", conflicts.Load())
	}
	// Writes are refused: the disk file was never read, so an empty-list write
	// would silently drop r-keep. The failed first load is a "storage not
	// ready" condition — NOT a corrupt file (the file is valid): the error
	// says to reload/restart, and carries no file path (it reaches MCP tool
	// results and the UI).
	if _, err := svc.Create(CreateInput{Body: "新提醒", InMinutes: intPtr(5)}); !errors.Is(err, ErrStorageUnready) || errors.Is(err, ErrCorruptFile) {
		t.Fatalf("Create must be refused with ErrStorageUnready after a failed first load: %v", err)
	} else if strings.Contains(err.Error(), path) || strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("the storage-unready error must not mention the file path or corruption: %v", err)
	}
	// Delete of an unknown id reports ErrNotFound (nothing is deleted, the file
	// is untouched); a later Create is still refused.
	if err := svc.Delete("r-keep"); err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete must not succeed after a failed first load: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != seed {
		t.Fatalf("the unread reminders file must stay untouched:\n%s", raw)
	}
	// Once a Load succeeds the store becomes writable again and keeps r-keep.
	if err := svc.Load(); err != nil {
		t.Fatalf("later Load: %v", err)
	}
	if _, ok := svc.Get("r-keep"); !ok {
		t.Fatal("r-keep must be loaded")
	}
	if _, err := svc.Create(CreateInput{Body: "新提醒", InMinutes: intPtr(5)}); err != nil {
		t.Fatalf("Create after a successful Load: %v", err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), "r-keep") || !strings.Contains(string(raw), "新提醒") {
		t.Fatalf("both reminders must be persisted:\n%s", raw)
	}
}
