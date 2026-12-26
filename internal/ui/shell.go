package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/screens"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

const sceneBackupBeforeChristmasKey = "stage.sceneBeforeChristmas"

func normalizeSkin(skin stage.SkinID) stage.SkinID {
	if skin == stage.SkinChristmas {
		return stage.SkinChristmas
	}
	return stage.SkinDefault
}

func loadSceneBackup(kv stage.KVStore) (stage.SceneState, bool) {
	if kv == nil {
		return stage.SceneState{}, false
	}
	raw, ok := kv.GetString(sceneBackupBeforeChristmasKey)
	if !ok || raw == "" {
		return stage.SceneState{}, false
	}
	var sc stage.SceneState
	if err := json.Unmarshal([]byte(raw), &sc); err != nil {
		return stage.SceneState{}, false
	}
	if sc.Place != stage.SceneDesk && sc.Place != stage.SceneLounge {
		return stage.SceneState{}, false
	}
	if sc.Time != stage.SceneNoon && sc.Time != stage.SceneNight {
		return stage.SceneState{}, false
	}
	if sc.Mode != stage.SceneModeAuto && sc.Mode != stage.SceneModeManual {
		sc.Mode = stage.SceneModeAuto
	}
	return sc, true
}

func saveSceneBackup(kv stage.KVStore, sc stage.SceneState) {
	if kv == nil {
		return
	}
	if raw, err := json.Marshal(sc); err == nil {
		kv.SetString(sceneBackupBeforeChristmasKey, string(raw))
	}
}

func clearSceneBackup(kv stage.KVStore) {
	if kv == nil {
		return
	}
	kv.SetString(sceneBackupBeforeChristmasKey, "")
}

// reconcileSkinScene 在启动挂载引擎前对圣诞覆盖场景与持久化基础场景备份做一致性对账：
//   - 圣诞皮肤且已有备份：保持当前圣诞覆盖场景与备份；
//   - 圣诞皮肤但无备份（老版本升级）：补存当前场景作为备份，便于后续切回默认恢复；
//   - 默认皮肤但仍残留备份（异常退出恢复）：恢复基础场景并清除备份。
func reconcileSkinScene(bus *stage.Bus, kv stage.KVStore, skin stage.SkinID) {
	if bus == nil {
		return
	}
	skin = normalizeSkin(skin)
	backup, hasBackup := loadSceneBackup(kv)
	if skin == stage.SkinChristmas {
		if !hasBackup {
			saveSceneBackup(kv, bus.Scene())
		}
		return
	}
	if hasBackup {
		clearSceneBackup(kv)
		bus.SetScene(backup.Place, backup.Time, backup.Mode)
	}
}

// pairSceneForSkin 在皮肤生效后联动背景场景：进圣诞前先将用户基础场景持久化到 KV 再覆盖书桌夜景，
// 切回默认时从 KV 恢复原基础场景并清除备份。
func pairSceneForSkin(bus *stage.Bus, kv stage.KVStore, skin stage.SkinID) {
	if bus == nil {
		return
	}
	skin = normalizeSkin(skin)
	if skin == stage.SkinChristmas {
		if _, hasBackup := loadSceneBackup(kv); !hasBackup {
			saveSceneBackup(kv, bus.Scene())
		}
		bus.SetScene(stage.SceneDesk, stage.SceneNight, stage.SceneModeManual)
		return
	}
	if backup, hasBackup := loadSceneBackup(kv); hasBackup {
		clearSceneBackup(kv)
		bus.SetScene(backup.Place, backup.Time, backup.Mode)
	}
}

type skinMountKey struct {
	Skin    stage.SkinID
	Version int
}

// ShellHandle exposes imperative navigation hooks for tray menus, OS notification taps,
// and deep links (always posted safely to the NSGo engine goroutine).
type ShellHandle struct {
	cx         *core.Scope
	nav        *base.Nav[Route]
	ctrl       *appstate.AppController
	redeem     *screens.RedeemFlowCoordinator
	previewEng atomic.Pointer[stage.Engine]
}

// PreviewEngine 返回舞台设置页当前挂载的独立预览引擎（未在预览页时为 nil）。
func (h *ShellHandle) PreviewEngine() *stage.Engine {
	if h == nil {
		return nil
	}
	return h.previewEng.Load()
}

// PendingRedeemFlow 返回当前待续跑且未过期的兑换登录事务（无则返回 nil）。
func (h *ShellHandle) PendingRedeemFlow() *screens.RedeemFlow {
	if h == nil || h.redeem == nil {
		return nil
	}
	return h.redeem.Pending(h.ctrl)
}

// NavigateTo pushes or focuses a route from a path such as "/reminders" or "/call".
func (h *ShellHandle) NavigateTo(path string) {
	if h == nil || h.cx == nil || h.cx.Disposed() || h.nav == nil {
		return
	}
	target := RouteFromPath(path)
	h.cx.Post(func() {
		if target.Name == RouteStage {
			h.nav.PopToRoot()
			return
		}
		h.nav.Push(target)
	})
}

// ShellOptions configures the root native Amadeus UI shell.
type ShellOptions struct {
	Ctrl            *appstate.AppController
	SkipBoot        bool
	SkipAutoConnect bool
	OnReady         func(handle *ShellHandle)
}

// AppShell builds the complete native NSGo root node hosting all 29 routes,
// the 4-layer sprite StageEngine lifecycle, AmNavDrawer, ToolConfirmDialog,
// ImageLightbox, ToastStack, BootLogoView, Android predictive back, and foreground recovery.
func AppShell(cx *core.Scope, opts ShellOptions) core.Node {
	theme.Apply(cx)

	ctrl := opts.Ctrl
	initialSkin := normalizeSkin(ctrl.Skin.Current())
	// 启动对账：恢复异常残留的圣诞场景备份，或为老版本圣诞用户补建备份。
	reconcileSkinScene(ctrl.StageBus, ctrl.KV, initialSkin)

	snapSig := core.NewSignalFunc(cx, ctrl.Snapshot(), func(a, b appstate.AppSnapshot) bool {
		return a.Version == b.Version
	})
	unsubSnap := ctrl.Subscribe(func(next appstate.AppSnapshot) {
		if cx.Disposed() {
			return
		}
		cx.Post(func() { snapSig.Set(next) })
	})
	cx.Cleanup(unsubSnap)

	nav := base.NewNav(cx, Route{Name: RouteStage})
	topRouteName := func() string {
		rs := nav.Routes()
		if len(rs) == 0 {
			return ""
		}
		return string(rs[len(rs)-1].Name)
	}

	drawerOpen := core.NewSignal(cx, false)
	skinPicker := core.NewSignal(cx, screens.SkinPickerState{})
	guestGateOpen := core.NewSignal(cx, false)
	bootVisible := core.NewSignal(cx, !opts.SkipBoot && !cx.Env().ReduceMotion())
	stageCache := stage.NewAssetImageCache(cx)
	stageEngineSig := core.NewSignal[*stage.Engine](cx, nil)

	// 按路由名记录页面底部 dock 高度（pt），供 AmGlobalOverlays 动态计算 Toast 避让偏移。
	toastInsets := core.NewSignalFunc(cx, map[string]core.Points{}, func(a, b map[string]core.Points) bool {
		return false
	})
	setToastInsetFor := func(routeName string, pt core.Points) {
		if pt < 0 {
			pt = 0
		}
		cur := toastInsets.GetUntracked()
		if prev, ok := cur[routeName]; ok && prev == pt {
			return
		}
		next := make(map[string]core.Points, len(cur)+1)
		for k, v := range cur {
			next[k] = v
		}
		next[routeName] = pt
		toastInsets.Set(next)
	}
	currentToastInset := func() core.Points {
		top := topRouteName()
		if pt, ok := toastInsets.Get()[top]; ok && pt > 0 {
			return pt
		}
		return 0
	}

	// 单一驱动的主舞台引擎挂载状态机（以下状态均仅在 NSGo 引擎 goroutine 读写；
	// 已核实 NSGo core.Scope.ReadAsset 通过 owner.Post 在引擎 goroutine 回调 done）。
	var defaultManifest *stage.SpriteManifest
	var mountSeq uint64
	var mountedKey skinMountKey
	var loadingActive bool
	var loadingKey skinMountKey
	var mountWaiters []func(error)
	var lastFailedKey skinMountKey
	var lastFailedErr error
	lastPairedSkin := initialSkin
	var switchSkinInFlight atomic.Int32

	resolveWaiters := func(err error) {
		ws := mountWaiters
		mountWaiters = nil
		for _, w := range ws {
			if w != nil {
				w(err)
			}
		}
	}

	loadEngine := func(skinManifest *stage.SpriteManifest, defManifest *stage.SpriteManifest) {
		oldEng := stageEngineSig.GetUntracked()
		eng := stage.NewEngine(stage.EngineOptions{
			BaseURL:         skinManifest.BaseURL,
			Manifest:        skinManifest,
			DefaultManifest: defManifest,
			DefaultBaseURL:  defManifest.BaseURL,
			BottomInset:     114,
			Loader:          stageCache,
		})
		_ = eng.Mount(430, 900)
		dp := ctrl.StageBus.Display()
		eng.SetAutoBlink(dp.AutoBlink)
		eng.SetBreathing(dp.Breathing)
		ctrl.StageBus.Attach(eng)
		stageEngineSig.Set(eng)
		if oldEng != nil {
			ctrl.StageBus.Detach(oldEng)
			oldEng.Destroy()
		}
	}

	requestMount := func(want skinMountKey, done func(error)) {
		if cx.Disposed() {
			if done != nil {
				done(context.Canceled)
			}
			return
		}
		if loadingActive && loadingKey == want {
			if done != nil {
				mountWaiters = append(mountWaiters, done)
			}
			return
		}
		if !loadingActive && mountedKey == want && stageEngineSig.GetUntracked() != nil {
			if done != nil {
				done(nil)
			}
			return
		}
		if !loadingActive && lastFailedErr != nil && lastFailedKey == want {
			if done != nil {
				done(lastFailedErr)
			}
			return
		}

		if len(mountWaiters) > 0 {
			resolveWaiters(fmt.Errorf("皮肤切换已被新的请求覆盖"))
		}
		mountSeq++
		seq := mountSeq
		loadingActive = true
		loadingKey = want
		lastFailedKey = skinMountKey{}
		lastFailedErr = nil
		if done != nil {
			mountWaiters = append(mountWaiters, done)
		}

		readManifest := func(assetURI, baseAsset string, cb func(*stage.SpriteManifest, error)) {
			cx.Run(func() {
				cx.ReadAsset(assetURI, func(data []byte, err error) {
					if seq != mountSeq || cx.Disposed() {
						return
					}
					if err != nil {
						cb(nil, err)
						return
					}
					if len(data) == 0 {
						cb(nil, errors.New("manifest 为空"))
						return
					}
					m, pErr := stage.ParseSpriteManifest(data, baseAsset)
					if pErr != nil {
						cb(nil, pErr)
						return
					}
					cb(m, nil)
				})
			})
		}

		ensureDefault := func(next func(*stage.SpriteManifest)) {
			if defaultManifest != nil {
				next(defaultManifest)
				return
			}
			readManifest("asset:sprites/manifest.json", stage.SpritesBaseAsset, func(m *stage.SpriteManifest, _ error) {
				if m == nil {
					m, _ = stage.ParseSpriteManifest([]byte(`{}`), stage.SpritesBaseAsset)
				}
				defaultManifest = m
				next(m)
			})
		}

		ensureDefault(func(defM *stage.SpriteManifest) {
			if seq != mountSeq || cx.Disposed() {
				return
			}
			if want.Skin == stage.SkinChristmas {
				readManifest("asset:sprites/christmas/manifest.json", stage.ChristmasSpritesBaseAsset, func(xM *stage.SpriteManifest, _ error) {
					if seq != mountSeq || cx.Disposed() {
						return
					}
					loadingActive = false
					if xM == nil {
						mountErr := errors.New("圣诞皮肤资源加载失败，已回退默认皮肤")
						lastFailedKey = want
						lastFailedErr = mountErr
						if stageEngineSig.GetUntracked() == nil || mountedKey.Skin != stage.SkinDefault {
							loadEngine(defM, defM)
							mountedKey = skinMountKey{Skin: stage.SkinDefault, Version: want.Version}
						}
						resolveWaiters(mountErr)
						// 若非手动 SwitchSkin 触发（例如启动/登录后 Skin.Sync），主动提示并回滚本地 Store。
						if switchSkinInFlight.Load() == 0 {
							ctrl.Toast(mountErr.Error(), "error")
							go func() {
								_ = ctrl.Skin.Select(context.Background(), stage.SkinDefault, false)
							}()
						}
						return
					}
					loadEngine(xM, defM)
					mountedKey = want
					if lastPairedSkin != stage.SkinChristmas {
						pairSceneForSkin(ctrl.StageBus, ctrl.KV, stage.SkinChristmas)
						lastPairedSkin = stage.SkinChristmas
					}
					resolveWaiters(nil)
				})
				return
			}
			loadingActive = false
			loadEngine(defM, defM)
			mountedKey = want
			if lastPairedSkin != stage.SkinDefault {
				pairSceneForSkin(ctrl.StageBus, ctrl.KV, stage.SkinDefault)
				lastPairedSkin = stage.SkinDefault
			}
			resolveWaiters(nil)
		})
	}

	// 单一驱动：监听快照版本变化并同步读取 SkinStore 的当前皮肤与版本，
	// 避免旧快照里的 Skin 与新 SkinStore.Version 撕裂成中间组合，统一触发主引擎挂载与场景配对。
	skinMemo := core.NewMemo(cx, func() skinMountKey {
		_ = snapSig.Get()
		return skinMountKey{
			Skin:    normalizeSkin(ctrl.Skin.Current()),
			Version: ctrl.Skin.Version(),
		}
	})
	cx.Effect(func() {
		want := skinMemo.Get()
		if lastFailedErr != nil && want != lastFailedKey {
			lastFailedKey = skinMountKey{}
			lastFailedErr = nil
		}
		if want != mountedKey || stageEngineSig.GetUntracked() == nil {
			if lastFailedErr != nil && want == lastFailedKey {
				return
			}
			requestMount(want, nil)
		}
	})

	cx.Cleanup(func() {
		mountSeq++
		loadingActive = false
		resolveWaiters(context.Canceled)
		if eng := stageEngineSig.GetUntracked(); eng != nil {
			ctrl.StageBus.Detach(eng)
			eng.Destroy()
		}
	})

	ctrl.StageBus.StartAutoTick()

	// Route incoming calls straight to /call
	var lastCallSeen bool
	cx.Effect(func() {
		hasCall := snapSig.Get().IncomingCall != nil
		if hasCall && !lastCallSeen {
			nav.Push(Route{Name: RouteIncomingCall})
		}
		lastCallSeen = hasCall
	})

	// Foreground self-heal: refresh time of day, poll pending external payment order, reconnect if needed.
	cx.Effect(func() {
		if cx.Env().Lifecycle() == core.LifecycleActive {
			ctrl.StageBus.RefreshAutoTime()
			go func() {
				ctrl.OrderWatcher.PollOnce(context.Background())
				if ctrl.Auth.IsLoggedIn() {
					_ = ctrl.EnsureSession(context.Background(), "")
				}
			}()
		}
	})

	// Android predictive back / hardware back priority: Lightbox -> Confirm -> SkinPicker -> Drawer -> Nav stack.
	cx.OnBackPress(func() bool {
		s := snapSig.GetUntracked()
		if len(s.LightboxImage) > 0 || s.LightboxURL != "" {
			ctrl.CloseLightbox()
			return true
		}
		if s.PendingConfirm != nil {
			ctrl.ResolveToolConfirm(false)
			return true
		}
		if next, handled := skinPicker.GetUntracked().ClosePanel(); handled {
			skinPicker.Set(next)
			return true
		}
		if guestGateOpen.GetUntracked() {
			guestGateOpen.Set(false)
			return true
		}
		if drawerOpen.GetUntracked() {
			drawerOpen.Set(false)
			return true
		}
		if nav.Depth() > 0 {
			nav.Pop(1)
			return true
		}
		return false
	})

	// Desktop Escape key dismisses active overlays (skin picker / drawer / lightbox).
	cx.OnKey("escape", func() {
		if next, handled := skinPicker.GetUntracked().ClosePanel(); handled {
			skinPicker.Set(next)
			return
		}
		if guestGateOpen.GetUntracked() {
			guestGateOpen.Set(false)
			return
		}
		if drawerOpen.GetUntracked() {
			drawerOpen.Set(false)
			return
		}
		s := snapSig.GetUntracked()
		if len(s.LightboxImage) > 0 || s.LightboxURL != "" {
			ctrl.CloseLightbox()
		}
	})

	redeemCoord := screens.NewRedeemFlowCoordinator()
	handle := &ShellHandle{cx: cx, nav: nav, ctrl: ctrl, redeem: redeemCoord}
	if opts.OnReady != nil {
		opts.OnReady(handle)
	}

	// Auto-connect logged-in users or local mode at startup.
	if !opts.SkipAutoConnect {
		var bootOnboardingDone bool
		startupCtx := cx.Context()
		go func() {
			if ctrl.Auth.IsLoggedIn() {
				// 皮肤同步后由上方单一驱动 Effect 自动重挂主引擎与联动场景。
				ctrl.Skin.Sync(startupCtx)
				// 对持久登录但尚未完成权限引导的升级用户，启动时补做一次性权限页导航。
				if !ctrl.PermissionsSeen() && !cx.Disposed() {
					cx.Post(func() {
						if cx.Disposed() || bootOnboardingDone {
							return
						}
						if !ctrl.PermissionsSeen() && topRouteName() == string(RouteStage) {
							bootOnboardingDone = true
							nav.Push(Route{Name: RoutePermissions})
						}
					})
				}
			}
			if ctrl.Auth.IsLoggedIn() || ctrl.Prefs.Get().BackendMode == backend.ModeLocal {
				_ = ctrl.EnsureSession(startupCtx, "")
			}
		}()
	}

	shellCtx := cx.Context()
	deps := &screens.Deps{
		Ctrl:              ctrl,
		Snap:              snapSig,
		StageEngine:       stageEngineSig,
		StageCache:        stageCache,
		DrawerOpen:        drawerOpen,
		SkinPicker:        skinPicker,
		GuestGateOpen:     guestGateOpen,
		Redeem:            redeemCoord,
		TopRoute:          topRouteName,
		SwitchBackendMode: ctrl.SwitchBackendMode,
		OnPreviewEngine: func(eng *stage.Engine) {
			handle.previewEng.Store(eng)
		},
		Push: func(name string, param ...string) {
			p := ""
			if len(param) > 0 {
				p = param[0]
			}
			nav.Push(Route{Name: RouteName(name), Param: p})
		},
		Replace: func(name string, param ...string) {
			p := ""
			if len(param) > 0 {
				p = param[0]
			}
			nav.Replace(Route{Name: RouteName(name), Param: p})
		},
		Pop: func() {
			if nav.Depth() > 0 {
				nav.Pop(1)
			}
		},
		PopToRoot: func() { nav.PopToRoot() },
		SwitchSkin: func(skin stage.SkinID) error {
			skin = normalizeSkin(skin)
			prev := normalizeSkin(ctrl.Skin.Current())
			switchSkinInFlight.Add(1)
			defer switchSkinInFlight.Add(-1)

			if err := ctrl.Skin.Select(context.Background(), skin, ctrl.Auth.IsLoggedIn()); err != nil {
				ctrl.Toast("切换皮肤失败："+err.Error(), "error")
				return err
			}
			effective := normalizeSkin(ctrl.Skin.Current())
			wantKey := skinMountKey{Skin: effective, Version: ctrl.Skin.Version()}
			if cx.Disposed() {
				return context.Canceled
			}
			doneCh := make(chan error, 1)
			cx.Post(func() {
				requestMount(wantKey, func(err error) {
					select {
					case doneCh <- err:
					default:
					}
				})
			})
			var mountErr error
			select {
			case mountErr = <-doneCh:
			case <-shellCtx.Done():
				return shellCtx.Err()
			}
			if mountErr != nil {
				// 引擎挂载失败：本地回滚 SkinStore（不发起网络请求），保持 UI 与回退引擎一致。
				// 若服务端已记录本次选择（登录态），尽力把服务端选择也改回 prev；
				// 老服务端可能没有 /selection 接口（返回 404），忽略该回写错误。
				if ctrl.Auth.IsLoggedIn() {
					_ = ctrl.Skin.Select(context.Background(), prev, true)
				} else {
					_ = ctrl.Skin.Select(context.Background(), prev, false)
				}
				ctrl.Toast("切换皮肤失败："+mountErr.Error(), "error")
				return mountErr
			}
			if effective == stage.SkinChristmas {
				ctrl.Toast("已切换为圣诞皮肤", "success")
			} else {
				ctrl.Toast("已切换为默认皮肤", "success")
			}
			return nil
		},
	}

	drawerItems := []components.NavDrawerItem{
		{ID: "stage", Title: "舞台", Sub: "主对话与立绘互动", OnPress: func() { nav.PopToRoot() }},
		{ID: "history", Title: "RINE 对话记录", Sub: "文字消息与历史会话", OnPress: func() { nav.Push(Route{Name: RouteHistory}) }},
		{ID: "voice", Title: "实时语音通话", Sub: "OS 3A 全双工语音与视频", OnPress: func() { nav.Push(Route{Name: RouteVoice}) }},
		{ID: "vision", Title: "视觉识别", Sub: "拍照或选图让她帮你看", OnPress: func() { nav.Push(Route{Name: RouteVision}) }},
		{ID: "memory", Title: "她的记忆", Sub: "用户档案与她的笔记", OnPress: func() { nav.Push(Route{Name: RouteMemory}) }},
		{ID: "tools", Title: "她能做的事", Sub: "24 项客户端 MCP 能力", OnPress: func() { nav.Push(Route{Name: RouteTools}) }},
		{ID: "alarms", Title: "闹钟", Sub: "Steins;Gate 铃声与来电", OnPress: func() { nav.Push(Route{Name: RouteAlarms}) }},
		{ID: "music", Title: "她的歌单", Sub: "上传与流式试听音乐", OnPress: func() { nav.Push(Route{Name: RouteMusic}) }},
		{ID: "profile", Title: "我的 / 积分与订阅", Sub: "账户、充值、订单与统计", OnPress: func() { nav.Push(Route{Name: RouteProfile}) }},
		{ID: "reminders", Title: "桌面本地提醒", Sub: "本机定时通知调度", OnPress: func() { nav.Push(Route{Name: RouteReminders}) }},
		{ID: "system", Title: "桌面系统能力", Sub: "MCP 与系统扩展开关", OnPress: func() { nav.Push(Route{Name: RouteSystem}) }},
		{ID: "settings", Title: "设置", Sub: "双后端、偏好、铃声与退出", OnPress: func() { nav.Push(Route{Name: RouteSettings}) }},
	}

	stackNode := nav.Stack(
		core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: theme.Bg},
		func(cx *core.Scope, route Route, _ func() int) base.NavPage {
			pageDeps := *deps
			rName := string(route.Name)
			pageDeps.SetToastInset = func(pt core.Points) {
				setToastInsetFor(rName, pt)
			}
			return base.NavPage{
				HeaderHidden: true,
				Style:        core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: theme.Bg},
				Children:     []core.Node{renderRoute(cx, &pageDeps, route)},
			}
		},
	)

	bootOverlay := core.Show{
		When: func() bool { return bootVisible.Get() },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{
					Position: core.Absolute,
					Top:      core.Pt(0),
					Left:     core.Pt(0),
					Right:    core.Pt(0),
					Bottom:   core.Pt(0),
					ZIndex:   10000,
				},
				Children: []core.Node{
					stage.BootLogoView(cx, stage.BootLogoProps{
						OnDone: func() { bootVisible.Set(false) },
					}),
				},
			}
		},
	}

	return core.View{
		TestID: "am-app-shell",
		Style: core.Style{
			Position:   core.Relative,
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Background: theme.Bg,
		},
		Children: []core.Node{
			stackNode,
			components.AmNavDrawer(
				func() bool { return drawerOpen.Get() },
				func() { drawerOpen.Set(false) },
				drawerItems,
			),
			components.AmGlobalOverlays(
				func() appstate.AppSnapshot { return snapSig.Get() },
				func(allow bool) { ctrl.ResolveToolConfirm(allow) },
				func() { ctrl.CloseLightbox() },
				func(id uint64) { ctrl.DismissToast(id) },
				components.WithToastBottomInset(currentToastInset),
			),
			bootOverlay,
		},
	}
}

func renderRoute(cx *core.Scope, d *screens.Deps, r Route) core.Node {
	switch r.Name {
	case RouteStage:
		return screens.StageScreen(cx, d)
	case RouteMemory:
		return screens.MemoryScreen(cx, d)
	case RouteTools:
		return screens.ToolsScreen(cx, d)
	case RouteProfile:
		return screens.ProfileScreen(cx, d)
	case RouteLogin:
		return screens.LoginScreen(cx, d)
	case RouteRegister:
		return screens.RegisterScreen(cx, d)
	case RouteRetrievePassword:
		return screens.RetrievePasswordScreen(cx, d)
	case RoutePermissions:
		return screens.PermissionsScreen(cx, d)
	case RouteVoice:
		return screens.TogetherScreen(cx, d)
	case RouteIncomingCall:
		return screens.IncomingCallScreen(cx, d)
	case RouteVision:
		return screens.VisionScreen(cx, d)
	case RouteHistory:
		return screens.HistoryScreen(cx, d)
	case RouteSessionArchive:
		return screens.SessionArchiveScreen(cx, d)
	case RouteTranscript:
		return screens.TranscriptScreen(cx, d, r.Param)
	case RouteCredits:
		return screens.CreditsScreen(cx, d)
	case RouteSubscription:
		return screens.SubscriptionScreen(cx, d)
	case RouteOrders:
		return screens.OrdersScreen(cx, d)
	case RouteOrderDetail:
		return screens.OrderDetailScreen(cx, d, r.Param)
	case RouteUsage:
		return screens.UsageScreen(cx, d)
	case RouteModelPricing:
		return screens.ModelPricingScreen(cx, d)
	case RouteProfileEdit:
		return screens.ProfileEditScreen(cx, d)
	case RouteSettings:
		return screens.SettingsScreen(cx, d)
	case RouteStageSettings:
		return screens.StageSettingsScreen(cx, d)
	case RouteDevices:
		return screens.DevicesScreen(cx, d)
	case RouteAlarms:
		return screens.AlarmsScreen(cx, d)
	case RouteAlarmEdit:
		return screens.AlarmEditScreen(cx, d, r.Param)
	case RouteMusic:
		return screens.MusicScreen(cx, d)
	case RouteReminders:
		return screens.RemindersScreen(cx, d)
	case RouteSystem:
		return screens.SystemScreen(cx, d)
	default:
		return screens.StageScreen(cx, d)
	}
}
