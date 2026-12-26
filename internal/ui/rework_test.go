package ui_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/camera"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/media"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui"
)

func TestLoginSkinSyncRemountsMainEngineAndPairsScene(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user/login":
			fmt.Fprint(w, `{"code":0,"data":{"token":"mock"}}`)
		case "/user/info":
			fmt.Fprint(w, `{"code":0,"data":{"id":"5","username":"AA"}}`)
		case "/api/skin-config":
			fmt.Fprint(w, `{"code":0,"data":{"current":"christmas","effective":"christmas","skinVersion":7}}`)
		case "/agent/list":
			fmt.Fprint(w, `{"code":0,"data":[]}`)
		default:
			fmt.Fprint(w, `{"code":0,"data":null}`)
		}
	}))
	defer srv.Close()

	kv := &testMemKV{m: map[string]string{}}
	ctrl, _ := newTestControllerWithKV(t, kv)
	ctrl.Prefs.Update(func(p *appstate.AppPrefs) { p.ManagerBaseURL = srv.URL })

	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	app.WaitUntil(2*time.Second, func() bool { return ctrl.StageBus.Engine() != nil })
	oldEng := ctrl.StageBus.Engine()

	handle.NavigateTo("/login")
	app.WaitFor("id:am-screen-login", 2*time.Second)
	app.Type("id:am-login-username", "u")
	app.Type("id:am-login-password", "p")
	app.Type("id:am-login-captcha", "c")
	app.Press("id:am-login-submit")

	app.WaitUntil(3*time.Second, func() bool {
		eng := ctrl.StageBus.Engine()
		return ctrl.Skin.Current() == stage.SkinChristmas && eng != nil && eng != oldEng
	})

	newEng := ctrl.StageBus.Engine()
	bgPath, _ := newEng.BackgroundPath(stage.SceneDesk, stage.SceneNight)
	frontPath := newEng.Snapshot().Body.FrontPath
	if !strings.Contains(frontPath, "christmas") && !strings.Contains(bgPath, "christmas") {
		t.Fatalf("expected christmas engine paths, got front=%q bg=%q", frontPath, bgPath)
	}
	wantScene := stage.SceneState{Place: stage.SceneDesk, Time: stage.SceneNight, Mode: stage.SceneModeManual}
	if got := ctrl.StageBus.Scene(); got != wantScene {
		t.Fatalf("scene after login christmas sync = %+v, want %+v", got, wantScene)
	}
	if raw, ok := kv.GetString("stage.sceneBeforeChristmas"); !ok || strings.TrimSpace(raw) == "" {
		t.Fatalf("expected persisted scene backup in KV, got (%q, %v)", raw, ok)
	}
}

func TestChristmasSceneBackupSurvivesRestart(t *testing.T) {
	kv := &testMemKV{m: map[string]string{}}
	ctrl1, _ := newTestControllerWithKV(t, kv)
	origScene := ctrl1.StageBus.Scene()

	app1 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl1,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	app1.WaitFor("id:am-screen-stage", 2*time.Second)
	app1.Press("id:am-stage-skin")
	app1.WaitFor("id:am-skin-opt-christmas", 2*time.Second)
	app1.Press("id:am-skin-opt-christmas")
	app1.WaitUntil(2*time.Second, func() bool {
		sc := ctrl1.StageBus.Scene()
		return ctrl1.Skin.Current() == stage.SkinChristmas &&
			sc.Place == stage.SceneDesk && sc.Time == stage.SceneNight && sc.Mode == stage.SceneModeManual
	})
	ctrl1.Close()

	// 模拟应用重启：复用同一个 KV 构造新的 AppController 与 AppShell。
	ctrl2, _ := newTestControllerWithKV(t, kv)
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl2,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	app2.WaitFor("id:am-screen-stage", 2*time.Second)
	app2.WaitUntil(2*time.Second, func() bool { return ctrl2.StageBus.Engine() != nil })
	wantChristmas := stage.SceneState{Place: stage.SceneDesk, Time: stage.SceneNight, Mode: stage.SceneModeManual}
	if got := ctrl2.StageBus.Scene(); got != wantChristmas {
		t.Fatalf("after restart in christmas scene = %+v, want %+v", got, wantChristmas)
	}

	// 切回默认皮肤应恢复重启前的原始基础场景并清除备份。
	if err := ctrl2.Skin.Select(context.Background(), stage.SkinDefault, false); err != nil {
		t.Fatalf("Skin.Select default failed: %v", err)
	}
	app2.WaitUntil(2*time.Second, func() bool {
		return ctrl2.StageBus.Scene() == origScene
	})
	if raw, ok := kv.GetString("stage.sceneBeforeChristmas"); ok && raw != "" {
		t.Fatalf("expected backup cleared after restoring default, got %q", raw)
	}
}

func TestSwitchSkinChristmasManifestMissingRollsBack(t *testing.T) {
	resRoot := filepath.Join("..", "..", "cmd", "amadeus-nsgo", "resources")
	missingChristmasReader := nsgotest.AssetReader(func(_ context.Context, path string, _ func(loaded, total int64)) ([]byte, error) {
		clean := strings.TrimPrefix(path, "asset:")
		if clean == "sprites/christmas/manifest.json" {
			return nil, os.ErrNotExist
		}
		return os.ReadFile(filepath.Join(resRoot, filepath.FromSlash(clean)))
	})

	ctrl, _ := newTestController(t)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 800), missingChristmasReader)

	app.WaitUntil(2*time.Second, func() bool { return ctrl.StageBus.Engine() != nil })
	origEng := ctrl.StageBus.Engine()

	app.Press("id:am-stage-skin")
	app.WaitFor("id:am-skin-picker", 2*time.Second)
	app.Press("id:am-skin-opt-christmas")

	app.WaitUntil(3*time.Second, func() bool {
		for _, toast := range ctrl.Snapshot().Toasts {
			if strings.Contains(toast.Text, "圣诞皮肤资源加载失败") || strings.Contains(toast.Text, "切换皮肤失败") {
				return true
			}
		}
		return false
	})
	app.WaitUntil(2*time.Second, func() bool {
		return ctrl.Skin.Current() == stage.SkinDefault
	})
	// FinishSelect(err) 保持面板打开以便用户重试。
	if !app.Exists("id:am-skin-picker") {
		t.Fatal("skin picker modal should stay open after mount failure")
	}
	if ctrl.StageBus.Engine() != origEng {
		if strings.Contains(ctrl.StageBus.Engine().Snapshot().Body.FrontPath, "christmas") {
			t.Fatalf("main engine must stay on default skin after rollback, got %q", ctrl.StageBus.Engine().Snapshot().Body.FrontPath)
		}
	}
}

func TestRedeemFlowResumesThroughRealLoginAndToastsAfterPopToRoot(t *testing.T) {
	started := make(chan struct{}, 1)
	released := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user/login":
			fmt.Fprint(w, `{"code":0,"data":{"token":"mock"}}`)
		case "/user/info":
			fmt.Fprint(w, `{"code":0,"data":{"id":"5","username":"AA"}}`)
		case "/api/skin-config":
			fmt.Fprint(w, `{"code":0,"data":{"current":"default","effective":"default","skinVersion":1}}`)
		case "/redeem-code/redeem":
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-released:
			case <-time.After(3 * time.Second):
			}
			fmt.Fprint(w, `{"code":0,"data":{"success":true}}`)
		case "/agent/list":
			fmt.Fprint(w, `{"code":0,"data":[]}`)
		default:
			fmt.Fprint(w, `{"code":0,"data":null}`)
		}
	}))
	defer srv.Close()

	ctrl, _ := newTestController(t)
	ctrl.Prefs.Update(func(p *appstate.AppPrefs) { p.ManagerBaseURL = srv.URL })
	// 模拟已看过权限页的老用户：登录成功后 NavigatePostAuth 执行 PopToRoot（销毁旧 credits 页）再重推 credits。
	ctrl.MarkPermissionsSeen()

	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	handle.NavigateTo("/credits")
	app.WaitFor("id:am-redeem-input", 2*time.Second)
	app.Type("id:am-redeem-input", "MOCK")
	app.Press("id:am-redeem-submit")

	app.WaitFor("id:am-screen-login", 2*time.Second)
	app.Type("id:am-login-username", "mock")
	app.Type("id:am-login-password", "mock")
	app.Type("id:am-login-captcha", "mock")
	app.Press("id:am-login-submit")

	app.WaitUntil(3*time.Second, func() bool { return len(started) > 0 })
	// 确保 PopToRoot 已结算销毁旧页面后再释放兑换响应。
	app.Settle()
	close(released)

	app.WaitUntil(3*time.Second, func() bool {
		for _, toast := range ctrl.Snapshot().Toasts {
			if strings.Contains(toast.Text, "兑换成功") {
				return true
			}
		}
		return false
	})
	if handle.PendingRedeemFlow() != nil || ctrl.PendingRedeemCode() != "" {
		t.Fatalf("pending redeem flow should be cleared after completion, flow=%+v code=%q", handle.PendingRedeemFlow(), ctrl.PendingRedeemCode())
	}
}

func TestRedeemFlowCancelledWhenLoginBackedOut(t *testing.T) {
	var redeemCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/redeem-code/redeem" {
			redeemCalls.Add(1)
		}
		fmt.Fprint(w, `{"code":0,"data":null}`)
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
	}, nsgotest.Size(430, 800), resourceAssetReader())

	handle.NavigateTo("/credits")
	app.WaitFor("id:am-redeem-input", 2*time.Second)
	app.Type("id:am-redeem-input", "TESTCODE")
	app.Press("id:am-redeem-submit")
	app.WaitFor("id:am-screen-login", 2*time.Second)

	// 用户从登录页点返回取消登录 → 取消兑换事务但保留输入框草稿。
	app.Press("id:am-header-back")
	app.WaitFor("id:am-redeem-input", 2*time.Second)
	if handle.PendingRedeemFlow() != nil || ctrl.PendingRedeemCode() != "" {
		t.Fatalf("expected redeem flow cancelled on login back, flow=%+v code=%q", handle.PendingRedeemFlow(), ctrl.PendingRedeemCode())
	}
	if got := app.Find("id:am-redeem-input").Text; got != "TESTCODE" {
		t.Fatalf("expected redeem draft preserved after cancel, got %q", got)
	}

	// 之后登录不应再自动续跑已取消的兑换码。
	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-x", UserID: "42"})
	app.Settle()
	time.Sleep(120 * time.Millisecond)
	app.Settle()
	if got := redeemCalls.Load(); got != 0 {
		t.Fatalf("cancelled redeem flow must not auto-redeem on later login, calls=%d", got)
	}
}

func TestRedeemFlowNotResumedAcrossAccountsAfterFailedLogin(t *testing.T) {
	var redeemCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user/login":
			fmt.Fprint(w, `{"code":500,"msg":"密码错误","data":null}`)
		case "/redeem-code/redeem":
			redeemCalls.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"success":true}}`)
		default:
			fmt.Fprint(w, `{"code":0,"data":null}`)
		}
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
	}, nsgotest.Size(430, 800), resourceAssetReader())

	handle.NavigateTo("/credits")
	app.WaitFor("id:am-redeem-input", 2*time.Second)
	app.Type("id:am-redeem-input", "ACCTCODE")
	app.Press("id:am-redeem-submit")
	app.WaitFor("id:am-screen-login", 2*time.Second)

	app.Type("id:am-login-username", "userA")
	app.Type("id:am-login-password", "wrong")
	app.Type("id:am-login-captcha", "1234")
	app.Press("id:am-login-submit")
	app.WaitFor("text:密码错误", 2*time.Second)

	// 登录失败留在登录页后返回离开：取消原兑换事务。
	app.Press("id:am-header-back")
	app.WaitFor("id:am-redeem-input", 2*time.Second)
	if handle.PendingRedeemFlow() != nil {
		t.Fatal("flow must be cancelled after backing out of failed login")
	}

	// 另一账号 B 登录并进入积分页，不得误兑换原兑换码。
	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-b", UserID: "99"})
	handle.NavigateTo("/credits")
	app.WaitFor("id:am-redeem-input", 2*time.Second)
	app.Settle()
	time.Sleep(120 * time.Millisecond)
	app.Settle()
	if got := redeemCalls.Load(); got != 0 {
		t.Fatalf("account B must not auto-redeem cancelled flow from account A, calls=%d", got)
	}
}

func TestStageSettingsPreviewSerializesRapidClicks(t *testing.T) {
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
	app.WaitUntil(2*time.Second, func() bool { return handle.PreviewEngine() != nil })

	app.Press("id:am-stage-emo-happy")
	app.Press("id:am-stage-emo-sad")
	app.Press("id:am-stage-emo-surprised")

	app.WaitUntil(2*time.Second, func() bool {
		eng := handle.PreviewEngine()
		return eng != nil && eng.CurrentExpression() == "sided_surprised"
	})
}

func TestStageSettingsPreviewRemountReplaysSelectedEmotion(t *testing.T) {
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
	app.WaitUntil(2*time.Second, func() bool { return handle.PreviewEngine() != nil })
	oldPrev := handle.PreviewEngine()

	app.Press("id:am-stage-emo-happy")
	app.WaitUntil(2*time.Second, func() bool {
		return oldPrev.CurrentExpression() == "happy"
	})

	// 切换圣诞皮肤触发 preview 重挂，新 preview 实例必须重放已选中的 happy 情绪（圣诞包映射为 xmas_happy）。
	app.Press("id:am-stage-skin-christmas")
	app.WaitUntil(3*time.Second, func() bool {
		cur := handle.PreviewEngine()
		return cur != nil && cur != oldPrev && cur.CurrentExpression() == "xmas_happy"
	})

	// 选中 neutral 后切回默认皮肤，重挂时也必须重放 neutral（不跳过 neutral）。
	xmasPrev := handle.PreviewEngine()
	app.Press("id:am-stage-emo-neutral")
	app.WaitUntil(2*time.Second, func() bool {
		return xmasPrev.CurrentExpression() == "xmas_normal"
	})
	app.Press("id:am-stage-skin-default")
	app.WaitUntil(3*time.Second, func() bool {
		cur := handle.PreviewEngine()
		// 默认皮肤 manifest 将 neutral 映射为 eyes_closed。
		return cur != nil && cur != xmasPrev && cur.CurrentExpression() == "eyes_closed"
	})
}

func TestPermissionsScreenDoesNotMarkSeenOnMountOnly(t *testing.T) {
	ctrl, _ := newTestController(t)
	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	handle.NavigateTo("/permissions")
	app.WaitFor("id:am-screen-permissions", 2*time.Second)
	app.WaitForGone("text:检测中", 2*time.Second)
	if ctrl.PermissionsSeen() {
		t.Fatal("permissionsSeen must remain false after mount only")
	}

	// 不点完成按钮而是直接切回根页（模拟程序退出或 PopToRoot）也不应标记 seen。
	handle.NavigateTo("/")
	app.WaitFor("id:am-screen-stage", 2*time.Second)
	if ctrl.PermissionsSeen() {
		t.Fatal("permissionsSeen must remain false when leaving without done/back")
	}
}

func TestStartupRoutesLoggedInUpgradedUserToPermissionsOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/agent/list" {
			fmt.Fprint(w, `{"code":0,"data":[]}`)
			return
		}
		fmt.Fprint(w, `{"code":0,"data":null}`)
	}))
	defer srv.Close()

	kv := &testMemKV{m: map[string]string{
		"token": "persisted-upgrade-token",
	}}
	ctrl1, _ := newTestControllerWithKV(t, kv)
	ctrl1.Prefs.Update(func(p *appstate.AppPrefs) { p.ManagerBaseURL = srv.URL })

	app1 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl1,
			SkipBoot:        true,
			SkipAutoConnect: false,
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	app1.WaitFor("id:am-screen-permissions", 3*time.Second)
	if ctrl1.PermissionsSeen() {
		t.Fatal("permissionsSeen should still be false before user taps done")
	}
	app1.Press("id:am-header-back")
	app1.WaitFor("id:am-screen-stage", 2*time.Second)
	if !ctrl1.PermissionsSeen() {
		t.Fatal("permissionsSeen should be true after tapping done/back")
	}
	ctrl1.Close()

	// 第二次启动（同 KV）不再重复弹出权限引导页。
	ctrl2, _ := newTestControllerWithKV(t, kv)
	ctrl2.Prefs.Update(func(p *appstate.AppPrefs) { p.ManagerBaseURL = srv.URL })
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl2,
			SkipBoot:        true,
			SkipAutoConnect: false,
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	app2.WaitFor("id:am-screen-stage", 2*time.Second)
	time.Sleep(150 * time.Millisecond)
	app2.Settle()
	if app2.Exists("id:am-screen-permissions") {
		t.Fatal("second startup must not push /permissions again once seen")
	}
}

func TestPermissionManualGrantNotOverridden(t *testing.T) {
	ctrl, _ := newTestController(t)
	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	handle.NavigateTo("/permissions")
	app.WaitFor("id:am-sysperm-mic >> text:未申请", 2*time.Second)
	app.Press("id:am-sysperm-mic")
	app.WaitFor("id:am-sysperm-mic >> text:已授权", 2*time.Second)
	time.Sleep(100 * time.Millisecond)
	app.Settle()
	if !app.Exists("id:am-sysperm-mic >> text:已授权") {
		t.Fatal("manual mic grant should stay 已授权")
	}
}

func TestToastStackDoesNotOverlapStagePTT(t *testing.T) {
	ctrl, _ := newTestController(t)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "fake"})
	app.WaitFor("id:am-stage-ptt", 2*time.Second)
	app.WaitFor("id:am-stage-dock", 2*time.Second)
	app.Settle()

	for _, safeBottom := range []core.Points{0, 34} {
		var e core.Environment
		e.SafeArea.Bottom = safeBottom
		app.SetEnvironment(e)
		app.Settle()

		ctrl.Toast("测试避让", "info")
		app.WaitFor("id:am-toast", 2*time.Second)
		app.Settle()

		ptt := app.Find("id:am-stage-ptt").Bounds()
		toast := app.Find("id:am-toast").Bounds()
		toastBottom := toast.Origin.Y + toast.Size.Height
		pttTop := ptt.Origin.Y
		if toastBottom > pttTop {
			t.Fatalf("safeBottom=%v: toast overlaps stage PTT: toast=%+v (bottom=%.1f) ptt=%+v (top=%.1f)", safeBottom, toast, toastBottom, ptt, pttTop)
		}
		app.Press("id:am-toast")
		app.WaitForGone("id:am-toast", 2*time.Second)
	}
}

func TestStageDisconnectedSendPreservesDraftAndHistory(t *testing.T) {
	ctrl, _ := newTestController(t)
	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-offline", UserID: "7"})

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	app.WaitFor("id:am-stage-input", 2*time.Second)
	app.Type("id:am-stage-input", "unsent stage text")
	app.Press("id:am-stage-send")

	app.WaitFor("id:am-toast", 2*time.Second)
	if len(ctrl.Snapshot().Messages) != 0 {
		t.Fatalf("disconnected stage send must not persist message, got %+v", ctrl.Snapshot().Messages)
	}
	if got := app.Find("id:am-stage-input").Text; got != "unsent stage text" {
		t.Fatalf("disconnected stage send must preserve draft, got %q", got)
	}
}

func TestTogetherCameraToggleUsesVideoSession(t *testing.T) {
	ctrl, _ := newTestController(t)
	var handle *ui.ShellHandle
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ctrl.Camera = media.NewCameraPipeline(cx)
		return ui.AppShell(cx, ui.ShellOptions{
			Ctrl:            ctrl,
			SkipBoot:        true,
			SkipAutoConnect: true,
			OnReady:         func(h *ui.ShellHandle) { handle = h },
		})
	}, nsgotest.Size(430, 800), resourceAssetReader())

	app.SetCameraDevices(camera.Device{
		ID:      "front-cam",
		Name:    "Front Camera",
		Facing:  camera.FacingFront,
		Default: true,
	})

	handle.NavigateTo("/voice")
	app.WaitFor("id:am-voice-camera", 2*time.Second)
	app.Press("id:am-voice-camera")
	app.WaitFor("id:am-voice-pip", 2*time.Second)

	app.EmitCameraFrame(camera.Frame{})
	app.Settle()
	if !app.Exists("id:am-voice-pip") {
		t.Fatal("camera PIP should remain visible after emitting frame")
	}

	app.Press("id:am-voice-camera")
	app.WaitForGone("id:am-voice-pip", 2*time.Second)

	// 再次开启摄像头并模拟异步中断错误：应恢复 camOn=false（PIP 消失）并显示中文错误提示。
	app.Press("id:am-voice-camera")
	app.WaitFor("id:am-voice-pip", 2*time.Second)
	app.InterruptCamera(camera.ErrDenied)
	app.WaitForGone("id:am-voice-pip", 2*time.Second)
	app.WaitFor("id:am-toast", 2*time.Second)
}
