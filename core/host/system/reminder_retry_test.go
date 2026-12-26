package system

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// timerCount returns total timers created on fakeClock (including active and stopped).
func (c *fakeClock) timerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

func (c *fakeClock) activeTimerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped {
			n++
		}
	}
	return n
}

func writeRemindersJSON(t *testing.T, path string, items []Reminder) {
	t.Helper()
	raw, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		t.Fatalf("marshal reminders: %v", err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatalf("write reminders file: %v", err)
	}
}

func TestRetryDeliveryDailyKeepsSchedule(t *testing.T) {
	now := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)
	nextAt := "2026-12-27T03:26:00Z"
	clock := newFakeClock(now)
	host := &fakeHost{}
	path := filepath.Join(t.TempDir(), "reminders.json")

	orig := Reminder{
		ID:             "rem-daily-1",
		Title:          "早起打卡",
		Body:           "每天 03:26 UTC 喝水",
		At:             nextAt,
		Repeat:         "daily",
		Weekday:        0,
		Enabled:        true,
		CreatedAt:      "2026-12-20T03:26:00Z",
		NextAt:         nextAt,
		DeliveryStatus: "failed",
		DeliveryError:  "notification was not shown",
	}
	writeRemindersJSON(t, path, []Reminder{orig})

	svc := NewReminderService(ReminderOptions{
		Host:  host,
		Path:  path,
		Now:   clock.Now,
		After: clock.After,
	})
	defer svc.Close()
	if err := svc.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	svc.Start()

	timersBefore := clock.timerCount()
	activeBefore := clock.activeTimerCount()

	got, err := svc.RetryDelivery(orig.ID)
	if err != nil {
		t.Fatalf("RetryDelivery(daily) error = %v", err)
	}

	// 验证通知内容与数量。
	notifs := host.list()
	if len(notifs) != 1 {
		t.Fatalf("notifications len = %d, want 1", len(notifs))
	}
	if notifs[0].Title != orig.Title || notifs[0].Body != orig.Body {
		t.Fatalf("notification mismatch: got %+v", notifs[0])
	}

	// 验证计划字段与定时器完全未被改动。
	if got.ID != orig.ID || got.At != nextAt || got.NextAt != nextAt ||
		got.Repeat != "daily" || got.Weekday != 0 || !got.Enabled {
		t.Fatalf("RetryDelivery altered daily schedule: got %+v", got)
	}
	if got.DeliveryStatus != "delivered" || got.DeliveryError != "" {
		t.Fatalf("expected delivered status cleared error, got %+v", got)
	}
	list := svc.List()
	if len(list) != 1 {
		t.Fatalf("List len = %d, want 1", len(list))
	}
	if list[0].ID != orig.ID || list[0].At != nextAt || list[0].NextAt != nextAt ||
		list[0].Repeat != "daily" || list[0].Weekday != 0 || !list[0].Enabled {
		t.Fatalf("List()[0] schedule changed: got %+v", list[0])
	}
	if clock.timerCount() != timersBefore || clock.activeTimerCount() != activeBefore {
		t.Fatalf("RetryDelivery must not add/replace timers: total %d->%d, active %d->%d",
			timersBefore, clock.timerCount(), activeBefore, clock.activeTimerCount())
	}

	// 连续第二次 RetryDelivery 仍可再次投递，且仍不改计划。
	if _, err := svc.RetryDelivery(orig.ID); err != nil {
		t.Fatalf("second RetryDelivery error = %v", err)
	}
	if len(host.list()) != 2 {
		t.Fatalf("sequential second RetryDelivery should notify again, got %d", len(host.list()))
	}

	// 原定时器仍在原 NextAt（2026-12-27T03:26:00Z）准时触发并推进到次日。
	targetTime, _ := time.Parse(time.RFC3339, nextAt)
	clock.Advance(targetTime.Sub(now))
	if len(host.list()) != 3 {
		t.Fatalf("original scheduled timer did not fire at %s, got %d notifs", nextAt, len(host.list()))
	}
	afterScheduled, _ := svc.Get(orig.ID)
	wantNext := "2026-12-28T03:26:00Z"
	if afterScheduled.NextAt != wantNext {
		t.Fatalf("after scheduled fire NextAt = %s, want %s", afterScheduled.NextAt, wantNext)
	}
}

func TestRetryDeliveryWeeklyKeepsSchedule(t *testing.T) {
	now := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)
	nextAt := "2026-12-28T09:00:00Z" // Monday (ISO 1)
	clock := newFakeClock(now)
	host := &fakeHost{}
	path := filepath.Join(t.TempDir(), "reminders.json")

	orig := Reminder{
		ID:             "rem-weekly-1",
		Title:          "周会",
		Body:           "每周一 09:00",
		At:             nextAt,
		Repeat:         "weekly",
		Weekday:        1,
		Enabled:        true,
		CreatedAt:      "2026-12-20T09:00:00Z",
		NextAt:         nextAt,
		DeliveryStatus: "failed",
		DeliveryError:  "notification was not shown",
	}
	writeRemindersJSON(t, path, []Reminder{orig})

	svc := NewReminderService(ReminderOptions{
		Host:  host,
		Path:  path,
		Now:   clock.Now,
		After: clock.After,
	})
	defer svc.Close()
	if err := svc.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	svc.Start()
	timersBefore := clock.timerCount()

	got, err := svc.RetryDelivery(orig.ID)
	if err != nil {
		t.Fatalf("RetryDelivery(weekly) error = %v", err)
	}
	if got.ID != orig.ID || got.At != nextAt || got.NextAt != nextAt ||
		got.Repeat != "weekly" || got.Weekday != 1 || !got.Enabled ||
		got.DeliveryStatus != "delivered" || got.DeliveryError != "" {
		t.Fatalf("weekly reminder state unexpected: %+v", got)
	}
	if len(host.list()) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(host.list()))
	}
	if clock.timerCount() != timersBefore {
		t.Fatalf("weekly retry created new timer: %d -> %d", timersBefore, clock.timerCount())
	}
}

func TestRetryDeliveryOnceReenablesAndDelivers(t *testing.T) {
	now := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)
	clock := newFakeClock(now)
	host := &fakeHost{}
	path := filepath.Join(t.TempDir(), "reminders.json")

	recentAt := now.Add(-60 * time.Second).Format(time.RFC3339)
	expiredAt := now.Add(-10 * time.Minute).Format(time.RFC3339)
	recentSuccessAt := now.Add(-30 * time.Second).Format(time.RFC3339)

	writeRemindersJSON(t, path, []Reminder{
		{
			ID:             "once-recent-retry",
			Title:          "喝水",
			Body:           "窗口内重试",
			At:             recentAt,
			Repeat:         "once",
			Enabled:        false,
			CreatedAt:      now.Add(-2 * time.Minute).Format(time.RFC3339),
			DeliveryStatus: "failed",
			DeliveryError:  "notification was not shown",
		},
		{
			ID:             "once-recent-ok",
			Title:          "吃药",
			Body:           "窗口内直接成功",
			At:             recentSuccessAt,
			Repeat:         "once",
			Enabled:        false,
			CreatedAt:      now.Add(-2 * time.Minute).Format(time.RFC3339),
			DeliveryStatus: "failed",
			DeliveryError:  "notification was not shown",
		},
		{
			ID:             "once-expired",
			Title:          "看构建",
			Body:           "超窗口重排",
			At:             expiredAt,
			Repeat:         "once",
			Enabled:        false,
			CreatedAt:      now.Add(-15 * time.Minute).Format(time.RFC3339),
			DeliveryStatus: "failed",
			DeliveryError:  "missed delivery window expired",
		},
	})

	svc := NewReminderService(ReminderOptions{
		Host:  host,
		Path:  path,
		Now:   clock.Now,
		After: clock.After,
	})
	defer svc.Close()
	if err := svc.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	svc.Start()

	// 1. 已消费且 At=now-60s（补发窗口内）：若本次通知仍失败，应重新启用（Enabled=true）并进入 pendingMissed 重试预算。
	host.mu.Lock()
	host.notifyErr = errors.New("temporary notify error")
	host.mu.Unlock()

	gotFail, err := svc.RetryDelivery("once-recent-retry")
	if err == nil {
		t.Fatal("expected delivery error when host fails")
	}
	if len(host.list()) != 1 {
		t.Fatalf("expected 1 notification attempt, got %d", len(host.list()))
	}
	if !gotFail.Enabled || gotFail.At != recentAt || gotFail.NextAt != recentAt {
		t.Fatalf("windowed once failed retry should stay enabled with original At: %+v", gotFail)
	}
	if attempts, _, hasPending := svc.PendingState("once-recent-retry"); !hasPending || attempts != 1 {
		t.Fatalf("expected pendingMissed entry with attempts=1, got has=%v attempts=%d", hasPending, attempts)
	}

	// 修复 host 后对处于 Enabled=true 且 pendingMissed 存在的 once 再次重试：立即送达并消费。
	host.mu.Lock()
	host.notifyErr = nil
	host.mu.Unlock()
	gotRecovered, err := svc.RetryDelivery("once-recent-retry")
	if err != nil {
		t.Fatalf("RetryDelivery(pending once) error = %v", err)
	}
	if len(host.list()) != 2 {
		t.Fatalf("expected 2 notifications total, got %d", len(host.list()))
	}
	if gotRecovered.DeliveryStatus != "delivered" || gotRecovered.DeliveryError != "" || gotRecovered.Enabled {
		t.Fatalf("delivered once should be consumed with delivered status: %+v", gotRecovered)
	}

	// 2. 已消费且 At=now-30s（补发窗口内），host 正常：立即通知并送达。
	gotOK, err := svc.RetryDelivery("once-recent-ok")
	if err != nil {
		t.Fatalf("RetryDelivery(once-recent-ok) error = %v", err)
	}
	if len(host.list()) != 3 || host.list()[2].ID != "amadeus:reminder:once-recent-ok" {
		t.Fatalf("expected immediate delivery for once-recent-ok, got %+v", host.list())
	}
	if gotOK.DeliveryStatus != "delivered" || gotOK.DeliveryError != "" || gotOK.LastFiredAt == "" {
		t.Fatalf("unexpected once-recent-ok state: %+v", gotOK)
	}

	// 3. 已消费且 At 超过 5 分钟前：同一 ID 重排到 now+1min、Enabled=true、NextAt 非空、DeliveryStatus 清空、不立即通知。
	beforeCount := len(host.list())
	gotResched, err := svc.RetryDelivery("once-expired")
	if err != nil {
		t.Fatalf("RetryDelivery(once-expired) error = %v", err)
	}
	if len(host.list()) != beforeCount {
		t.Fatalf("expired once reschedule must not notify immediately, got %d -> %d", beforeCount, len(host.list()))
	}
	wantAt := now.Add(time.Minute).Format(time.RFC3339)
	if gotResched.ID != "once-expired" || gotResched.At != wantAt || gotResched.NextAt != wantAt ||
		!gotResched.Enabled || gotResched.DeliveryStatus != "" || gotResched.DeliveryError != "" {
		t.Fatalf("expired once reschedule state unexpected: %+v (want At=%s)", gotResched, wantAt)
	}

	// 推进 1 分钟后应正常按计划触发。
	clock.Advance(time.Minute)
	if len(host.list()) != beforeCount+1 || host.list()[beforeCount].ID != "amadeus:reminder:once-expired" {
		t.Fatalf("rescheduled once did not fire after 1min: %+v", host.list())
	}
}

func TestRetryDeliveryClosedReturnsErrClosed(t *testing.T) {
	now := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)
	clock := newFakeClock(now)
	host := &fakeHost{}
	path := filepath.Join(t.TempDir(), "reminders.json")
	var masterEnabled atomic.Bool
	masterEnabled.Store(true)

	svc := NewReminderService(ReminderOptions{
		Host:    host,
		Path:    path,
		Enabled: masterEnabled.Load,
		Now:     clock.Now,
		After:   clock.After,
	})
	svc.Start()
	r, err := svc.Create(CreateInput{Body: "测试关闭", Time: "06:00", Repeat: "daily"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// 不存在的 ID 返回 ErrNotFound。
	if _, err := svc.RetryDelivery("missing-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RetryDelivery(missing) = %v, want ErrNotFound", err)
	}

	// 总开关关闭时返回明确错误且不发送通知。
	masterEnabled.Store(false)
	if _, err := svc.RetryDelivery(r.ID); err == nil || !strings.Contains(err.Error(), "提醒总开关已关闭") {
		t.Fatalf("RetryDelivery(master off) = %v, want 提醒总开关已关闭", err)
	}
	if len(host.list()) != 0 {
		t.Fatalf("master off must not notify, got %d", len(host.list()))
	}
	masterEnabled.Store(true)

	// Close 后返回 ErrClosed。
	svc.Close()
	if _, err := svc.RetryDelivery(r.ID); !errors.Is(err, ErrClosed) {
		t.Fatalf("RetryDelivery(closed) = %v, want ErrClosed", err)
	}
}

func TestRetryDeliveryRepeatedFailureKeepsSchedule(t *testing.T) {
	now := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)
	nextAt := "2026-12-27T03:26:00Z"
	clock := newFakeClock(now)
	host := &fakeHost{notifyErr: errors.New("notification service unavailable")}
	path := filepath.Join(t.TempDir(), "reminders.json")

	orig := Reminder{
		ID:             "rem-daily-fail",
		Title:          "每日站会",
		Body:           "同步进度",
		At:             nextAt,
		Repeat:         "daily",
		Enabled:        true,
		CreatedAt:      "2026-12-20T03:26:00Z",
		NextAt:         nextAt,
		DeliveryStatus: "failed",
		DeliveryError:  "old error",
	}
	writeRemindersJSON(t, path, []Reminder{orig})

	var failedCallbackID string
	svc := NewReminderService(ReminderOptions{
		Host:             host,
		Path:             path,
		Now:              clock.Now,
		After:            clock.After,
		OnDeliveryFailed: func(id string) { failedCallbackID = id },
	})
	defer svc.Close()
	if err := svc.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	svc.Start()
	timersBefore := clock.timerCount()

	got, err := svc.RetryDelivery(orig.ID)
	if err == nil || !strings.Contains(err.Error(), "notification service unavailable") {
		t.Fatalf("expected delivery error, got %v", err)
	}
	if got.DeliveryStatus != "failed" || !strings.Contains(got.DeliveryError, "notification service unavailable") {
		t.Fatalf("expected failed status and updated error, got %+v", got)
	}
	if got.ID != orig.ID || got.At != nextAt || got.NextAt != nextAt || got.Repeat != "daily" || !got.Enabled {
		t.Fatalf("failed retry must not alter schedule: got %+v", got)
	}
	if failedCallbackID != orig.ID {
		t.Fatalf("OnDeliveryFailed id = %q, want %q", failedCallbackID, orig.ID)
	}
	if _, _, hasPending := svc.PendingState(orig.ID); hasPending {
		t.Fatal("daily retry failure must not enter pendingMissed")
	}
	if clock.timerCount() != timersBefore {
		t.Fatalf("daily retry failure must not arm new timer: %d -> %d", timersBefore, clock.timerCount())
	}

	// 验证失败原因已持久化到磁盘。
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("read persisted reminders: %v", readErr)
	}
	if !strings.Contains(string(raw), "notification service unavailable") {
		t.Fatalf("persisted file missing updated deliveryError: %s", string(raw))
	}
}

type blockingNotifyHost struct {
	fakeHost
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (h *blockingNotifyHost) Notify(n Notification) error {
	c := h.calls.Add(1)
	if c == 1 {
		close(h.started)
		<-h.release
	}
	return h.fakeHost.Notify(n)
}

func TestRetryDeliveryConcurrentInFlightDeduplicates(t *testing.T) {
	now := time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC)
	clock := newFakeClock(now)
	host := &blockingNotifyHost{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	path := filepath.Join(t.TempDir(), "reminders.json")
	writeRemindersJSON(t, path, []Reminder{
		{
			ID:             "daily-inflight",
			Title:          "并发重试测试",
			Body:           "只应送达一次",
			At:             "2026-12-27T03:26:00Z",
			Repeat:         "daily",
			Enabled:        true,
			CreatedAt:      "2026-12-20T03:26:00Z",
			NextAt:         "2026-12-27T03:26:00Z",
			DeliveryStatus: "failed",
			DeliveryError:  "notification was not shown",
		},
	})

	svc := NewReminderService(ReminderOptions{
		Host:  host,
		Path:  path,
		Now:   clock.Now,
		After: clock.After,
	})
	defer svc.Close()
	if err := svc.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	svc.Start()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = svc.RetryDelivery("daily-inflight")
	}()

	<-host.started
	// 第一次投递仍在进行中，并发第二次调用应忽略重复并返回 nil。
	if _, err := svc.RetryDelivery("daily-inflight"); err != nil {
		t.Fatalf("concurrent RetryDelivery while inFlight returned error: %v", err)
	}
	close(host.release)
	wg.Wait()

	if host.calls.Load() != 1 {
		t.Fatalf("concurrent inFlight calls = %d, want 1", host.calls.Load())
	}

	// 第一次完成后，顺序再次调用应再次投递。
	if _, err := svc.RetryDelivery("daily-inflight"); err != nil {
		t.Fatalf("sequential RetryDelivery after completion returned error: %v", err)
	}
	if host.calls.Load() != 2 {
		t.Fatalf("sequential retry calls = %d, want 2", host.calls.Load())
	}
}
