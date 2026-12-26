package ui_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/ui"
)

func TestReminderSameIDRefreshUpdatesRow(t *testing.T) {
	ctrl, reminders := newTestController(t)
	*reminders = append(*reminders, system.Reminder{
		ID:      "same",
		Title:   "Before",
		Body:    "Before",
		Enabled: true,
		Repeat:  "daily",
		At:      "2026-12-26T03:26:00Z",
		NextAt:  "2026-12-26T03:26:00Z",
	})

	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	handle.NavigateTo("/reminders")
	app.WaitFor("id:am-reminder-row-same >> text:Before", 2*time.Second)
	app.WaitFor("id:am-reminder-row-same >> text:待触发", 2*time.Second)
	if app.Exists("id:am-reminder-retry-same") {
		t.Fatal("retry button must not be visible before failure")
	}

	// 同 ID 原地变为送达失败，点击「刷新」后复用行必须响应式更新。
	(*reminders)[0].DeliveryStatus = "failed"
	(*reminders)[0].DeliveryError = "notification was not shown"
	app.Press("text:刷新")

	app.WaitFor("id:am-reminder-retry-same", 2*time.Second)
	errView := app.WaitFor("id:am-reminder-error-same", 2*time.Second)
	if !strings.Contains(errView.Text, "系统未显示通知") {
		t.Fatalf("error view text = %q, want 系统未显示通知", errView.Text)
	}
	app.WaitFor("id:am-reminder-row-same >> text:送达失败", 2*time.Second)
	if app.Exists("id:am-reminder-row-same >> text:待触发") {
		t.Fatal("failed row must not still display 待触发")
	}

	// 同 ID 恢复为已送达，点击「刷新」后重试按钮与失败原因必须消失。
	(*reminders)[0].DeliveryStatus = "delivered"
	(*reminders)[0].DeliveryError = ""
	app.Press("text:刷新")

	app.WaitForGone("id:am-reminder-retry-same", 2*time.Second)
	app.WaitForGone("id:am-reminder-error-same", 2*time.Second)
	app.WaitFor("id:am-reminder-row-same >> text:待触发", 2*time.Second)
}

func TestModelPricingSameKeyRefreshUpdatesPrice(t *testing.T) {
	var round atomic.Int32
	ttsGate := make(chan struct{})
	var ttsGateOnce sync.Once
	releaseTTS := func() { ttsGateOnce.Do(func() { close(ttsGate) }) }
	defer releaseTTS()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("modelType") == "TTS" {
			<-ttsGate
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"id": "tts-1", "modelName": "TTS-Voice", "creditCost": 5},
				},
			})
			return
		}
		n := round.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": []map[string]any{
				{"id": "1", "modelName": "Same", "creditCost": float64(10 + n)},
				{"id": fmt.Sprintf("r%d", n), "modelName": fmt.Sprintf("Round%d", n), "creditCost": 9.0},
			},
		})
	}))
	defer srv.Close()

	ctrl, _ := newTestController(t)
	ctrl.Prefs.Update(func(p *appstate.AppPrefs) { p.ManagerBaseURL = srv.URL })

	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	handle.NavigateTo("/model-pricing")
	app.WaitFor("text:Round1", 2*time.Second)
	app.WaitFor("text:11 积分/次 ≈ 0.11 元", 2*time.Second)

	// 重新加载同一类别：同 key 行（id=1, modelName=Same）价格应响应式更新为 12 积分/次。
	app.Press("id:am-pricing-tab-llm")
	app.WaitFor("text:Round2", 2*time.Second)
	app.WaitFor("text:12 积分/次 ≈ 0.12 元", 2*time.Second)
	if app.Exists("text:11 积分/次 ≈ 0.11 元") {
		t.Fatal("stale price 11 积分/次 ≈ 0.11 元 must not remain after same-key refresh")
	}

	// 切换到 TTS 类别：在新结果返回前旧类别行必须立即隐藏，不能短暂保留。
	app.Press("id:am-pricing-tab-tts")
	app.WaitForGone("text:Round2", 2*time.Second)
	app.WaitForGone("id:am-pricing-list-card", 2*time.Second)
	releaseTTS()
	app.WaitFor("text:TTS-Voice", 2*time.Second)
	app.WaitFor("text:5 积分/次 ≈ 0.05 元", 2*time.Second)
}

func TestReminderRetryDailyKeepsScheduleViaHook(t *testing.T) {
	ctrl, reminders := newTestController(t)
	origNextAt := "2026-12-27T03:26:00Z"
	*reminders = append(*reminders, system.Reminder{
		ID:             "rem-daily",
		Title:          "每日早报",
		Body:           "每日早报",
		At:             origNextAt,
		NextAt:         origNextAt,
		Repeat:         "daily",
		Enabled:        true,
		DeliveryStatus: "failed",
		DeliveryError:  "notification was not shown",
	})

	var retryCalls atomic.Int32
	var gotID string
	var createCalls atomic.Int32
	origCreate := ctrl.Desktop.CreateReminder
	ctrl.Desktop.CreateReminder = func(r system.Reminder) (system.Reminder, error) {
		createCalls.Add(1)
		return origCreate(r)
	}
	ctrl.Desktop.RetryReminder = func(id string) (string, error) {
		retryCalls.Add(1)
		gotID = id
		(*reminders)[0].DeliveryStatus = "delivered"
		(*reminders)[0].DeliveryError = ""
		return "已重新发送提醒", nil
	}

	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	handle.NavigateTo("/reminders")
	app.WaitFor("id:am-reminder-retry-rem-daily", 2*time.Second)
	app.Press("id:am-reminder-retry-rem-daily")

	app.WaitFor("id:am-toast >> text:已重新发送", 2*time.Second)
	app.WaitForGone("id:am-reminder-retry-rem-daily", 2*time.Second)

	if retryCalls.Load() != 1 || gotID != "rem-daily" {
		t.Fatalf("RetryReminder calls=%d id=%q, want calls=1 id=rem-daily", retryCalls.Load(), gotID)
	}
	if createCalls.Load() != 0 {
		t.Fatalf("CreateReminder must not be called on retry, got %d calls", createCalls.Load())
	}
	if len(*reminders) != 1 || (*reminders)[0].NextAt != origNextAt || (*reminders)[0].Repeat != "daily" {
		t.Fatalf("daily reminder schedule mutated: %+v", *reminders)
	}
}

func TestReminderRetryWithoutHookShowsError(t *testing.T) {
	ctrl, reminders := newTestController(t)
	ctrl.Desktop.RetryReminder = nil
	*reminders = append(*reminders, system.Reminder{
		ID:             "rem-no-hook",
		Title:          "喝水提醒",
		Body:           "喝水提醒",
		At:             "2026-12-26T03:26:00Z",
		Repeat:         "once",
		Enabled:        false,
		DeliveryStatus: "failed",
		DeliveryError:  "notification was not shown",
	})

	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	handle.NavigateTo("/reminders")
	app.WaitFor("id:am-reminder-retry-rem-no-hook", 2*time.Second)
	app.Press("id:am-reminder-retry-rem-no-hook")

	app.WaitFor("id:am-toast >> text:当前环境不支持重试本地提醒", 2*time.Second)
	if len(*reminders) != 1 || (*reminders)[0].ID != "rem-no-hook" {
		t.Fatalf("reminders slice must stay untouched without hook: %+v", *reminders)
	}
}
