package ui_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui"
)

func TestMain(m *testing.M) {
	nsgotest.Main(m)
}

type testMemKV struct {
	mu sync.RWMutex
	m  map[string]string
}

func (k *testMemKV) GetString(key string) (string, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	v, ok := k.m[key]
	return v, ok
}

func (k *testMemKV) SetString(key, val string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[key] = val
}

func newTestController(t *testing.T) (*appstate.AppController, *[]system.Reminder) {
	t.Helper()
	kv := &testMemKV{m: map[string]string{}}
	var mu sync.Mutex
	reminders := []system.Reminder{}
	caps := config.DefaultSystemCapabilities()

	ctrl := appstate.NewAppController(appstate.ControllerOptions{
		KV:      kv,
		DataDir: t.TempDir(),
		Desktop: &appstate.DesktopHostHooks{
			PlatformName: "macos",
			ListReminders: func() []system.Reminder {
				mu.Lock()
				defer mu.Unlock()
				return append([]system.Reminder(nil), reminders...)
			},
			CreateReminder: func(r system.Reminder) (system.Reminder, error) {
				mu.Lock()
				defer mu.Unlock()
				if r.ID == "" {
					r.ID = "rem-" + time.Now().Format("150405.000")
				}
				reminders = append(reminders, r)
				return r, nil
			},
			DeleteReminder: func(id string) error {
				mu.Lock()
				defer mu.Unlock()
				out := reminders[:0]
				for _, r := range reminders {
					if r.ID != id {
						out = append(out, r)
					}
				}
				reminders = out
				return nil
			},
			GetCapabilities: func() (config.SystemCapabilities, bool, string) {
				mu.Lock()
				defer mu.Unlock()
				return caps, false, ""
			},
			SetCapabilities: func(next config.SystemCapabilities) error {
				mu.Lock()
				defer mu.Unlock()
				caps = next
				return nil
			},
		},
	})
	t.Cleanup(func() { ctrl.Close() })
	return ctrl, &reminders
}

func resourceAssetReader() nsgotest.Option {
	resRoot := filepath.Join("..", "..", "cmd", "amadeus-nsgo", "resources")
	return nsgotest.AssetReader(func(_ context.Context, path string, _ func(loaded, total int64)) ([]byte, error) {
		clean := strings.TrimPrefix(path, "asset:")
		return os.ReadFile(filepath.Join(resRoot, filepath.FromSlash(clean)))
	})
}

func TestRouteFromPathAllProductionRoutes(t *testing.T) {
	cases := map[string]ui.Route{
		"/":                  {Name: ui.RouteStage},
		"/chat":              {Name: ui.RouteStage},
		"#/memory":           {Name: ui.RouteMemory},
		"/tools":             {Name: ui.RouteTools},
		"/me":                {Name: ui.RouteProfile},
		"/login":             {Name: ui.RouteLogin},
		"/register":          {Name: ui.RouteRegister},
		"/retrieve-password": {Name: ui.RouteRetrievePassword},
		"/permissions":       {Name: ui.RoutePermissions},
		"/voice":             {Name: ui.RouteVoice},
		"/call?source=alarm": {Name: ui.RouteIncomingCall},
		"/vision":            {Name: ui.RouteVision},
		"/history":           {Name: ui.RouteHistory},
		"/history/sessions":  {Name: ui.RouteSessionArchive},
		"/history/sess-42":   {Name: ui.RouteTranscript, Param: "sess-42"},
		"/credits":           {Name: ui.RouteCredits},
		"/subscription":      {Name: ui.RouteSubscription},
		"/orders":            {Name: ui.RouteOrders},
		"/orders/ORD-99":     {Name: ui.RouteOrderDetail, Param: "ORD-99"},
		"/usage":             {Name: ui.RouteUsage},
		"/model-pricing":     {Name: ui.RouteModelPricing},
		"/profile/edit":      {Name: ui.RouteProfileEdit},
		"/settings":          {Name: ui.RouteSettings},
		"/stage-settings":    {Name: ui.RouteStageSettings},
		"/devices":           {Name: ui.RouteDevices},
		"/alarms":            {Name: ui.RouteAlarms},
		"/alarms/new":        {Name: ui.RouteAlarmEdit, Param: ""},
		"/alarms/7":          {Name: ui.RouteAlarmEdit, Param: "7"},
		"/music":             {Name: ui.RouteMusic},
		"/reminders":         {Name: ui.RouteReminders},
		"/system":            {Name: ui.RouteSystem},
	}
	for path, want := range cases {
		if got := ui.RouteFromPath(path); got != want {
			t.Errorf("RouteFromPath(%q) = %+v, want %+v", path, got, want)
		}
	}
}

func TestStageNullpoEasterEggAndSubtitle(t *testing.T) {
	ctrl, _ := newTestController(t)
	// Switch to local mode so the active composer (not the cloud guest gate) is mounted.
	ctrl.Prefs.Update(func(p *appstate.AppPrefs) { p.BackendMode = backend.ModeLocal })
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	app.WaitFor("id:am-screen-stage", 2*time.Second)
	app.WaitFor("id:am-stage-canvas", 2*time.Second)

	app.Type("id:am-stage-input", "ぬるぽ")
	app.Press("id:am-stage-send")

	app.WaitFor("id:am-stage-subtitle", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		msgs := ctrl.Snapshot().Messages
		for _, m := range msgs {
			if m.Role == "assistant" && strings.TrimSpace(m.Text) != "" {
				return true
			}
		}
		return false
	})
	app.WaitFor("id:am-stage-subtitle >> text:咔", 2*time.Second)
}

func TestNavDrawerAndMemoryCRUD(t *testing.T) {
	ctrl, _ := newTestController(t)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	app.Press("id:am-stage-menu")
	app.WaitFor("id:am-nav-drawer", 2*time.Second)
	app.Press("id:am-nav-memory")

	app.WaitFor("id:am-mem-add-input", 2*time.Second)
	app.Type("id:am-mem-add-input", "最喜欢喝 Dr Pepper")
	app.Press("id:am-mem-add-btn")

	app.WaitFor("text:最喜欢喝 Dr Pepper", 2*time.Second)
	entries := ctrl.Memory.Entries(appstate.MemoryTargetUser)
	if len(entries) != 1 || !strings.Contains(entries[0], "Dr Pepper") {
		t.Fatalf("expected persisted memory entry, got %v", entries)
	}
	app.Press("id:am-header-back")
	app.WaitFor("id:am-screen-stage", 2*time.Second)
}

func TestDesktopRemindersAndSystemNavigation(t *testing.T) {
	ctrl, _ := newTestController(t)
	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	if handle == nil {
		t.Fatal("OnReady handle not delivered")
	}
	handle.NavigateTo("/reminders")
	app.WaitFor("id:am-reminder-title", 2*time.Second)

	app.Type("id:am-reminder-title", "检查 NSGo 构建结果")
	app.Press("id:am-reminder-create")
	app.WaitFor("text:检查 NSGo 构建结果", 2*time.Second)

	handle.NavigateTo("/system")
	app.WaitFor("text:运行宿主平台：macos", 2*time.Second)
	app.WaitFor("text:内置 MCP 服务", 2*time.Second)
}

func TestSensitiveToolConfirmDialogDeny(t *testing.T) {
	ctrl, _ := newTestController(t)
	ctrl.Prefs.SetPermission("phone", true)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	resCh := make(chan appstate.CallToolResult, 1)
	go func() {
		resCh <- ctrl.Tools.Call(context.Background(), "self.phone.dial", map[string]any{
			"number": "+8613800138000",
		})
	}()

	app.WaitFor("id:am-tool-confirm-dialog", 2*time.Second)
	app.Press("id:am-confirm-deny")
	app.WaitForGone("id:am-tool-confirm-dialog", 2*time.Second)

	select {
	case res := <-resCh:
		if !res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "拒绝") {
			t.Fatalf("expected denied tool call result, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for denied tool call result")
	}
}

func TestIncomingCallAutoNavigationAndDecline(t *testing.T) {
	ctrl, _ := newTestController(t)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	ctrl.TriggerIncomingCall(platform.IncomingCall{
		Source:  "alarm",
		AlarmID: "7",
		Message: "起床做实验啦！",
	})

	app.WaitFor("id:am-screen-call", 2*time.Second)
	app.WaitFor("text:起床做实验啦！", 2*time.Second)
	app.Press("id:am-call-cancel")
	app.WaitFor("id:am-screen-stage", 2*time.Second)
}

func TestStageSkinPickerScenePairingAndStageSettingsPreview(t *testing.T) {
	ctrl, _ := newTestController(t)
	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	app.WaitFor("id:am-screen-stage", 2*time.Second)
	origScene := ctrl.StageBus.Scene()

	// Open skin picker panel from StageScreen right rail.
	app.Press("id:am-stage-skin")
	app.WaitFor("id:am-skin-picker", 2*time.Second)
	app.WaitFor("id:am-skin-opt-default", 2*time.Second)
	app.WaitFor("id:am-skin-opt-christmas", 2*time.Second)

	// Switch to Christmas skin -> pairs scene to desk/night and closes modal.
	app.Press("id:am-skin-opt-christmas")
	app.WaitForGone("id:am-skin-picker", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		sc := ctrl.StageBus.Scene()
		return ctrl.Skin.Current() == stage.SkinChristmas &&
			sc.Place == stage.SceneDesk && sc.Time == stage.SceneNight
	})

	// Re-open picker and dismiss via backdrop.
	app.Press("id:am-stage-skin")
	app.WaitFor("id:am-skin-picker", 2*time.Second)
	app.Press("id:am-skin-picker-backdrop")
	app.WaitForGone("id:am-skin-picker", 2*time.Second)

	// Switch back to Default skin -> restores original scene.
	app.Press("id:am-stage-skin")
	app.WaitFor("id:am-skin-picker", 2*time.Second)
	app.Press("id:am-skin-opt-default")
	app.WaitForGone("id:am-skin-picker", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool {
		sc := ctrl.StageBus.Scene()
		return ctrl.Skin.Current() == stage.SkinDefault && sc.Place == origScene.Place
	})

	// StageSettings preview: switch skin and tap emotion chip without breaking main stage.
	handle.NavigateTo("/stage-settings")
	app.WaitFor("id:am-stage-settings-preview", 2*time.Second)
	app.WaitFor("id:am-stage-skin-christmas", 2*time.Second)
	app.Press("id:am-stage-skin-christmas")
	app.WaitUntil(2*time.Second, func() bool {
		return ctrl.Skin.Current() == stage.SkinChristmas
	})
	app.Press("id:am-stage-emo-happy")
	app.Press("id:am-stage-skin-default")
	app.WaitUntil(2*time.Second, func() bool {
		return ctrl.Skin.Current() == stage.SkinDefault
	})
	app.Press("id:am-header-back")
	app.WaitFor("id:am-screen-stage", 2*time.Second)
}

func TestPermissionsScreenResolvesSystemPermissions(t *testing.T) {
	ctrl, _ := newTestController(t)
	if ctrl.PermissionsSeen() {
		t.Fatal("PermissionsSeen should start false")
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

	handle.NavigateTo("/permissions")
	app.WaitFor("id:am-screen-permissions", 2*time.Second)
	app.WaitFor("id:am-sysperm-mic", 2*time.Second)
	app.WaitFor("id:am-sysperm-cam", 2*time.Second)
	app.WaitFor("id:am-sysperm-notif", 2*time.Second)
	app.WaitFor("id:am-sysperm-loc", 2*time.Second)

	// None of the 4 system permission rows should remain stuck at "检测中".
	app.WaitForGone("text:检测中", 2*time.Second)
	app.WaitFor("id:am-sysperm-mic >> text:未申请", 2*time.Second)
	app.WaitFor("id:am-sysperm-cam >> text:未申请", 2*time.Second)
	app.WaitFor("id:am-sysperm-notif >> text:未申请", 2*time.Second)
	app.WaitFor("id:am-sysperm-loc >> text:未申请", 2*time.Second)
	if !ctrl.PermissionsSeen() {
		t.Fatal("visiting /permissions must mark permissionsSeen in KV")
	}
}

func TestSystemScreenDisablesInputControlP3P2(t *testing.T) {
	ctrl, _ := newTestController(t)
	var setCalls int
	origSet := ctrl.Desktop.SetCapabilities
	ctrl.Desktop.SetCapabilities = func(next config.SystemCapabilities) error {
		setCalls++
		return origSet(next)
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

	handle.NavigateTo("/system")
	app.WaitFor("text:输入控制能力 (P3-P2)", 2*time.Second)
	app.WaitFor("text:P3-P2 尚未交付，暂不可用", 2*time.Second)
	sw := app.WaitFor("id:am-system-input-control", 2*time.Second)
	if sw == nil || !sw.Props.Disabled {
		t.Fatalf("expected P3-P2 input control switch to be disabled, got %+v", sw)
	}
	if setCalls != 0 {
		t.Fatalf("SetCapabilities should not be called, got %d", setCalls)
	}
}

func TestStageSettingsEmotionChipsUpdateEngine(t *testing.T) {
	ctrl, _ := newTestController(t)
	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	handle.NavigateTo("/stage-settings")
	app.WaitFor("id:am-stage-settings-preview", 2*time.Second)
	app.WaitFor("id:am-stage-emo-happy", 2*time.Second)

	app.Press("id:am-stage-emo-happy")
	app.WaitUntil(2*time.Second, func() bool {
		eng := ctrl.StageBus.Engine()
		return eng != nil && eng.CurrentExpression() == "happy"
	})

	app.Press("id:am-stage-emo-surprised")
	app.WaitUntil(2*time.Second, func() bool {
		eng := ctrl.StageBus.Engine()
		return eng != nil && eng.CurrentExpression() == "sided_surprised"
	})
}

func TestStageGuestGateDialogAndLoginNavigation(t *testing.T) {
	ctrl, _ := newTestController(t)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	app.WaitFor("id:am-screen-stage", 2*time.Second)
	app.WaitFor("id:am-stage-guest-gate", 2*time.Second)

	// Tapping the guest gate opens the login prompt dialog; cancel dismisses it.
	app.Press("id:am-stage-guest-gate")
	app.WaitFor("id:am-guest-login-dialog", 2*time.Second)
	app.WaitFor("id:am-guest-login-dialog >> text:登录后开始对话", 2*time.Second)
	app.Press("id:am-guest-login-cancel")
	app.WaitForGone("id:am-guest-login-dialog", 2*time.Second)

	// Tapping confirm navigates to /login.
	app.Press("id:am-stage-guest-gate")
	app.WaitFor("id:am-guest-login-dialog", 2*time.Second)
	app.Press("id:am-guest-login-confirm")
	app.WaitFor("id:am-screen-login", 2*time.Second)
}

func TestHistoryScreenGuestSendShowsErrorNotSilentHang(t *testing.T) {
	ctrl, _ := newTestController(t)
	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 900), resourceAssetReader())

	handle.NavigateTo("/history")
	app.WaitFor("id:am-screen-history", 2*time.Second)

	app.Type("id:am-history-input", "ping test 123")
	app.Press("id:am-history-send")

	app.WaitFor("id:am-history-error", 2*time.Second)
	app.WaitFor("text:ping test 123", 2*time.Second)
	if ctrl.Snapshot().AwaitingReply {
		t.Fatal("HistoryScreen guest send must not hang in AwaitingReply")
	}
}
