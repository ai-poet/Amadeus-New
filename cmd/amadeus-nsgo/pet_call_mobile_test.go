package main

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

type fakeProactiveCallHost struct {
	mu          sync.Mutex
	embedded    bool
	triggerOK   bool
	scheduled   []scheduledProactiveCall
	cancelCount int
	triggered   []triggeredProactiveCall
}

type scheduledProactiveCall struct {
	at      time.Time
	title   string
	message string
	source  string
}

type triggeredProactiveCall struct {
	title   string
	message string
	source  string
	alarmID string
}

func (f *fakeProactiveCallHost) HasEmbeddedHost() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.embedded
}

func (f *fakeProactiveCallHost) ScheduleProactiveCall(triggerAt time.Time, title, message, source string) {
	f.mu.Lock()
	f.scheduled = append(f.scheduled, scheduledProactiveCall{
		at:      triggerAt,
		title:   title,
		message: message,
		source:  source,
	})
	f.mu.Unlock()
}

func (f *fakeProactiveCallHost) CancelProactiveCall() {
	f.mu.Lock()
	f.cancelCount++
	f.mu.Unlock()
}

func (f *fakeProactiveCallHost) TriggerIncomingCall(title, message, source, alarmID string, done func(bool)) {
	f.mu.Lock()
	f.triggered = append(f.triggered, triggeredProactiveCall{
		title:   title,
		message: message,
		source:  source,
		alarmID: alarmID,
	})
	ok := f.triggerOK
	f.mu.Unlock()
	if done != nil {
		done(ok)
	}
}

func resetPetCallDeliverDedupe() {
	petCallDeliverMu.Lock()
	petCallLastDeliver = time.Time{}
	petCallDeliverMu.Unlock()
}

func TestProactiveCallMobileDeliveryPrefersAndroidIncomingCallInBackground(t *testing.T) {
	resetPetCallDeliverDedupe()
	t.Cleanup(resetPetCallDeliverDedupe)

	var scope *core.Scope
	var hub *StageStateHub
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		hub = newStageStateHub(cx)
		authorizeTestQuotes(t, hub)
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid, Lifecycle: core.LifecycleBackground}), nsgotest.Size(390, 844))

	host := &fakeProactiveCallHost{embedded: true, triggerOK: true}
	var events []string
	err := deliverPetCallWithHost(scope, hub, host, func(ev string, _ any) {
		events = append(events, ev)
	}, petCallNotice{Title: "牧濑红莉栖", Body: "喂？现在方便接电话吗。"})
	if err != nil {
		t.Fatalf("deliverPetCallWithHost: %v", err)
	}
	if len(host.triggered) != 1 {
		t.Fatalf("expected 1 TriggerIncomingCall, got %d", len(host.triggered))
	}
	got := host.triggered[0]
	if got.source != proactiveCallSource || got.alarmID != petCallNotificationID || got.message != "喂？现在方便接电话吗。" {
		t.Fatalf("unexpected TriggerIncomingCall payload: %+v", got)
	}
	if len(events) != 0 {
		t.Fatalf("background mobile delivery must not emit foreground stage event, got %v", events)
	}
}

func TestProactiveCallMobileDeliveryFallsBackToNotificationWhenHostDeclines(t *testing.T) {
	resetPetCallDeliverDedupe()
	t.Cleanup(resetPetCallDeliverDedupe)

	var scope *core.Scope
	var hub *StageStateHub
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		hub = newStageStateHub(cx)
		authorizeTestQuotes(t, hub)
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid, Lifecycle: core.LifecycleBackground}), nsgotest.Size(390, 844))
	app.NotificationPermission = core.NotificationsGranted

	host := &fakeProactiveCallHost{embedded: true, triggerOK: false}
	err := deliverPetCallWithHost(scope, hub, host, func(string, any) {}, petCallNotice{
		Title: "牧濑红莉栖",
		Body:  "喂？接一下电话。",
	})
	if err != nil {
		t.Fatalf("deliverPetCallWithHost fallback: %v", err)
	}
	if len(host.triggered) != 1 {
		t.Fatalf("expected TriggerIncomingCall attempt before fallback, got %d", len(host.triggered))
	}
	for range 100 {
		app.Advance(20 * time.Millisecond)
		if len(app.Notifications) > 0 {
			break
		}
	}
	app.Settle()
	if len(app.Notifications) == 0 || app.Notifications[len(app.Notifications)-1].ID != petCallNotificationID {
		t.Fatalf("expected fallback ShowNotification %q, got %+v", petCallNotificationID, app.Notifications)
	}
}

func TestProactiveCallOnScheduleMirrorsAndCancelsWithoutCancellingOnClose(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, loc)
	enabled := true
	var mu sync.Mutex
	type schedEvt struct {
		at     time.Time
		notice petCallNotice
	}
	var events []schedEvt

	sched := newPetCallScheduler(petCallOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-calls.json"),
		Config: func() config.CallMeConfig {
			mu.Lock()
			defer mu.Unlock()
			cfg := config.DefaultSystemCapabilities().Fun.CallMe
			cfg.Enabled = enabled
			return cfg
		},
		AgentName: func() string { return "牧濑红莉栖" },
		Now:       func() time.Time { return now },
		After: func(time.Duration, func()) func() {
			return func() {}
		},
		IntN: func(int) int { return 0 },
		OnSchedule: func(nextAt time.Time, n petCallNotice) {
			mu.Lock()
			events = append(events, schedEvt{at: nextAt, notice: n})
			mu.Unlock()
		},
	})

	// 1. Start with enabled=true schedules future alarm with Kurisu quote.
	sched.Start()
	mu.Lock()
	if len(events) != 1 || events[0].at.IsZero() || events[0].notice.Body == "" {
		t.Fatalf("expected initial OnSchedule with future time and quote, got %+v", events)
	}
	mu.Unlock()

	// 2. Disabling via ReloadConfig sends zero time to cancel OS alarm.
	mu.Lock()
	enabled = false
	mu.Unlock()
	sched.ReloadConfig()
	mu.Lock()
	if len(events) != 2 || !events[1].at.IsZero() {
		t.Fatalf("expected cancel OnSchedule(zero) on disable, got %+v", events)
	}
	mu.Unlock()

	// 3. Re-enabling arms again; Close() must NOT cancel OS alarm (survives process kill).
	mu.Lock()
	enabled = true
	mu.Unlock()
	sched.ReloadConfig()
	mu.Lock()
	countBeforeClose := len(events)
	mu.Unlock()
	sched.Close()
	mu.Lock()
	if len(events) != countBeforeClose {
		t.Fatalf("Close() must not emit cancel OnSchedule, got %d -> %d", countBeforeClose, len(events))
	}
	mu.Unlock()
}

func TestProactiveCallRecordExternalDeliveryCountsAndDedupes(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 14, 0, 0, 0, loc)
	var scheduled []time.Time

	sched := newPetCallScheduler(petCallOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-calls.json"),
		Config: func() config.CallMeConfig {
			cfg := config.DefaultSystemCapabilities().Fun.CallMe
			cfg.Enabled = true
			return cfg
		},
		AgentName: func() string { return "牧濑红莉栖" },
		Now:       func() time.Time { return now },
		After: func(time.Duration, func()) func() {
			return func() {}
		},
		IntN: func(int) int { return 0 },
		OnSchedule: func(nextAt time.Time, _ petCallNotice) {
			if !nextAt.IsZero() {
				scheduled = append(scheduled, nextAt)
			}
		},
	})
	t.Cleanup(sched.Close)
	sched.Start()

	// Simulate Android AlarmReceiver delivering a call while Go was stopped.
	sched.RecordExternalDelivery("喂？方便说两句吗。")
	st := sched.Snapshot()
	if st.FiredToday != 1 {
		t.Fatalf("FiredToday = %d, want 1", st.FiredToday)
	}
	nextAt, err := time.Parse(time.RFC3339, st.NextAt)
	if err != nil {
		t.Fatalf("invalid NextAt %q: %v", st.NextAt, err)
	}
	if nextAt.Day() != 31 {
		t.Fatalf("after today's external delivery (maxPerDay=1), NextAt must move to next day, got %s", nextAt.Format(time.RFC3339))
	}

	// Repeating within petCallDedupeWindow (8s) must be ignored.
	now = now.Add(3 * time.Second)
	sched.RecordExternalDelivery("喂？方便说两句吗。")
	if got := sched.Snapshot().FiredToday; got != 1 {
		t.Fatalf("duplicate RecordExternalDelivery within dedupe window incremented FiredToday to %d", got)
	}
	if len(scheduled) < 2 {
		t.Fatalf("expected OnSchedule to update after RecordExternalDelivery, got %d schedules", len(scheduled))
	}
}

func TestAttachProactiveCallServiceWiresAndroidScheduleAndLiveReload(t *testing.T) {
	var scope *core.Scope
	var hub *StageStateHub
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		hub = newStageStateHub(cx)
		authorizeTestQuotes(t, hub)
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))

	sc := config.DefaultSystemCapabilities()
	sc.Fun.CallMe.Enabled = true
	var holder atomic.Pointer[capabilitiesState]
	holder.Store(newCapabilitiesState(sc, 0))

	sysHost := &shellSystemHost{
		capsHolder: &holder,
		platform:   "android",
	}
	rt := &bootedRuntime{
		sysHost:          sysHost,
		petCallStatePath: filepath.Join(t.TempDir(), "pet-calls.json"),
		agentNameFn:      func() string { return "牧濑红莉栖" },
	}
	host := &fakeProactiveCallHost{embedded: true, triggerOK: true}
	sched := attachProactiveCallService(scope, rt, hub, host, func(string, any) {}, func() bool { return false }, nil)
	if sched == nil {
		t.Fatal("attachProactiveCallService returned nil")
	}
	t.Cleanup(sched.Close)

	// Wait briefly for Start() goroutine to arm and notify Android host.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		host.mu.Lock()
		n := len(host.scheduled)
		host.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	host.mu.Lock()
	if len(host.scheduled) == 0 {
		host.mu.Unlock()
		t.Fatal("expected Android host ScheduleProactiveCall to be called on start")
	}
	first := host.scheduled[0]
	host.mu.Unlock()
	if first.source != proactiveCallSource || first.message == "" {
		t.Fatalf("unexpected scheduled payload: %+v", first)
	}

	// Disabling callMe and firing notifyFunChanged must cancel the Android OS alarm.
	scOff := sc
	scOff.Fun.CallMe.Enabled = false
	sysHost.publishCaps(scOff)
	sysHost.notifyFunChanged()

	host.mu.Lock()
	cancels := host.cancelCount
	host.mu.Unlock()
	if cancels == 0 {
		t.Fatal("expected CancelProactiveCall after disabling fun.callMe via notifyFunChanged")
	}
}

func TestAttachProactiveCallServiceReplaysColdStartExternalDeliveryBeforeStart(t *testing.T) {
	var scope *core.Scope
	var hub *StageStateHub
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		hub = newStageStateHub(cx)
		authorizeTestQuotes(t, hub)
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(390, 844))

	sc := config.DefaultSystemCapabilities()
	sc.Fun.CallMe.Enabled = true
	sc.Fun.CallMe.MaxPerDay = 1
	var holder atomic.Pointer[capabilitiesState]
	holder.Store(newCapabilitiesState(sc, 0))

	sysHost := &shellSystemHost{
		capsHolder: &holder,
		platform:   "android",
	}
	rt := &bootedRuntime{
		sysHost:          sysHost,
		petCallStatePath: filepath.Join(t.TempDir(), "pet-calls.json"),
		agentNameFn:      func() string { return "牧濑红莉栖" },
	}
	host := &fakeProactiveCallHost{embedded: true, triggerOK: true}
	sched := attachProactiveCallService(
		scope,
		rt,
		hub,
		host,
		func(string, any) {},
		func() bool { return false },
		[]string{"喂？离线主动来电已接听"},
	)
	t.Cleanup(sched.Close)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if sched.Snapshot().FiredToday >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := sched.Snapshot()
	if st.FiredToday != 1 {
		t.Fatalf("C11: cold-start pending external delivery not recorded, FiredToday=%d", st.FiredToday)
	}
}

func TestPetCallSchedulerConcurrentExternalDeliveryAndStartNoOverwrite(t *testing.T) {
	now := time.Date(2026, 12, 30, 11, 0, 0, 0, time.Local)
	for iter := range 20 {
		statePath := filepath.Join(t.TempDir(), "pet-calls.json")
		// Seed an existing state file with dayCount=0 so a racing stale Load() would wipe DayCount=1.
		seed := `{"dayCount":0,"countDate":"2026-12-30","lastText":"old"}`
		if err := os.WriteFile(statePath, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		sched := newPetCallScheduler(petCallOptions{
			StatePath: statePath,
			Config: func() config.CallMeConfig {
				return config.CallMeConfig{Enabled: true, WakingHours: "10:00-21:00", MaxPerDay: 1, MinGapHours: 6}
			},
			Now:   func() time.Time { return now },
			After: func(_ time.Duration, _ func()) func() { return func() {} },
		})

		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			sched.Start()
		}()
		go func() {
			defer wg.Done()
			sched.RecordExternalDelivery("并发离线来电")
		}()
		go func() {
			defer wg.Done()
			sched.RecordExternalDelivery("并发离线来电")
		}()
		wg.Wait()
		sched.Close()

		if got := sched.Snapshot().FiredToday; got != 1 {
			t.Fatalf("iter %d: concurrent Start + RecordExternalDelivery lost count: FiredToday=%d, want 1", iter, got)
		}
	}
}

func newPetCallAcceptedTestScheduler(t *testing.T, now *time.Time) *petCallScheduler {
	t.Helper()
	sched := newPetCallScheduler(petCallOptions{
		StatePath: filepath.Join(t.TempDir(), "pet-calls.json"),
		Config: func() config.CallMeConfig {
			cfg := config.DefaultSystemCapabilities().Fun.CallMe
			cfg.Enabled = true
			return cfg
		},
		AgentName: func() string { return "牧濑红莉栖" },
		Now:       func() time.Time { return *now },
		After: func(time.Duration, func()) func() {
			return func() {}
		},
		IntN: func(int) int { return 0 },
	})
	t.Cleanup(sched.Close)
	sched.Start()
	return sched
}

func TestProactiveCallAnsweredDeliveryDedupesAcrossRingWindow(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	for _, offset := range []time.Duration{9 * time.Second, 30 * time.Second, 59 * time.Second} {
		t.Run(offset.String(), func(t *testing.T) {
			now := time.Date(2026, 12, 31, 9, 0, 0, 0, loc)
			sched := newPetCallAcceptedTestScheduler(t, &now)
			sched.RecordExternalDelivery("喂？方便说两句吗。")
			before := sched.Snapshot()
			if before.FiredToday != 1 {
				t.Fatalf("setup FiredToday = %d, want 1", before.FiredToday)
			}
			now = now.Add(offset)
			sched.RecordAnsweredDelivery("喂？方便说两句吗。")
			after := sched.Snapshot()
			if after.FiredToday != 1 || after.LastFired != before.LastFired || after.NextAt != before.NextAt {
				t.Fatalf("answered at +%s double-counted: before=%+v after=%+v", offset, before, after)
			}
		})
	}
}

func TestProactiveCallAnsweredOfflineBackupStillCountsOnce(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 31, 9, 0, 10, 0, loc)
	sched := newPetCallAcceptedTestScheduler(t, &now)
	sched.RecordAnsweredDelivery("离线备份来电")
	st := sched.Snapshot()
	if st.FiredToday != 1 {
		t.Fatalf("offline backup answered FiredToday = %d, want 1", st.FiredToday)
	}
	if st.NextAt == "" {
		t.Fatal("offline backup answered must re-arm NextAt")
	}
	now = now.Add(3 * time.Second)
	sched.RecordAnsweredDelivery("离线备份来电")
	if got := sched.Snapshot().FiredToday; got != 1 {
		t.Fatalf("duplicate answered delivery incremented FiredToday to %d", got)
	}
}
