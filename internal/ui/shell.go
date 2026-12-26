package ui

import (
	"context"
	"sync"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/internal/appstate"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/ui/components"
	"github.com/ai-poet/amadeus-system-new/internal/ui/screens"
	"github.com/ai-poet/amadeus-system-new/internal/ui/theme"
)

// ShellHandle exposes imperative navigation hooks for tray menus, OS notification taps,
// and deep links (always posted safely to the NSGo engine goroutine).
type ShellHandle struct {
	cx  *core.Scope
	nav *base.Nav[Route]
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
	drawerOpen := core.NewSignal(cx, false)
	skinPicker := core.NewSignal(cx, screens.SkinPickerState{})
	guestGateOpen := core.NewSignal(cx, false)
	bootVisible := core.NewSignal(cx, !opts.SkipBoot && !cx.Env().ReduceMotion())
	stageCache := stage.NewAssetImageCache(cx)
	stageEngineSig := core.NewSignal[*stage.Engine](cx, nil)

	// Load default + selected skin manifests from packaged resources/sprites/ via cx.ReadAsset.
	// mountSeq prevents out-of-order async ReadAsset callbacks from overwriting a newer skin.
	var defaultManifest *stage.SpriteManifest
	var mountSeq uint64
	mountSkin := func(skin stage.SkinID) {
		mountSeq++
		seq := mountSeq

		loadEngine := func(skinManifest *stage.SpriteManifest, defManifest *stage.SpriteManifest) {
			if seq != mountSeq || cx.Disposed() {
				return
			}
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

		readManifest := func(assetURI, baseAsset string, done func(*stage.SpriteManifest)) {
			cx.Run(func() {
				cx.ReadAsset(assetURI, func(data []byte, err error) {
					if seq != mountSeq || cx.Disposed() {
						return
					}
					if err != nil || len(data) == 0 {
						done(nil)
						return
					}
					m, pErr := stage.ParseSpriteManifest(data, baseAsset)
					if pErr != nil {
						done(nil)
						return
					}
					done(m)
				})
			})
		}

		ensureDefault := func(next func(*stage.SpriteManifest)) {
			if defaultManifest != nil {
				next(defaultManifest)
				return
			}
			readManifest("asset:sprites/manifest.json", stage.SpritesBaseAsset, func(m *stage.SpriteManifest) {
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
			if skin == stage.SkinChristmas {
				readManifest("asset:sprites/christmas/manifest.json", stage.ChristmasSpritesBaseAsset, func(xM *stage.SpriteManifest) {
					if xM == nil {
						loadEngine(defM, defM)
						return
					}
					loadEngine(xM, defM)
				})
				return
			}
			loadEngine(defM, defM)
		})
	}

	// Pair Christmas skin with its desk/night Christmas room and restore the previous scene on Default.
	var sceneMu sync.Mutex
	var savedSceneBeforeChristmas *stage.SceneState
	pairSceneForSkin := func(skin stage.SkinID) {
		sceneMu.Lock()
		defer sceneMu.Unlock()
		if skin == stage.SkinChristmas {
			if savedSceneBeforeChristmas == nil {
				sc := ctrl.StageBus.Scene()
				savedSceneBeforeChristmas = &sc
			}
			ctrl.StageBus.SetScene(stage.SceneDesk, stage.SceneNight, stage.SceneModeManual)
			return
		}
		if savedSceneBeforeChristmas != nil {
			sc := *savedSceneBeforeChristmas
			savedSceneBeforeChristmas = nil
			ctrl.StageBus.SetScene(sc.Place, sc.Time, sc.Mode)
		}
	}

	mountSkin(ctrl.Skin.Current())
	cx.Cleanup(func() {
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

	handle := &ShellHandle{cx: cx, nav: nav}
	if opts.OnReady != nil {
		opts.OnReady(handle)
	}

	// Auto-connect logged-in users or local mode at startup.
	if !opts.SkipAutoConnect {
		startupCtx := cx.Context()
		go func() {
			if ctrl.Auth.IsLoggedIn() {
				before := ctrl.Skin.Current()
				ctrl.Skin.Sync(startupCtx)
				if after := ctrl.Skin.Current(); after != before && !cx.Disposed() {
					pairSceneForSkin(after)
					cx.Post(func() {
						if !cx.Disposed() {
							mountSkin(after)
						}
					})
				}
			}
			if ctrl.Auth.IsLoggedIn() || ctrl.Prefs.Get().BackendMode == "local" {
				_ = ctrl.EnsureSession(startupCtx, "")
			}
		}()
	}

	deps := &screens.Deps{
		Ctrl:          ctrl,
		Snap:          snapSig,
		StageEngine:   stageEngineSig,
		StageCache:    stageCache,
		DrawerOpen:    drawerOpen,
		SkinPicker:    skinPicker,
		GuestGateOpen: guestGateOpen,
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
			if skin != stage.SkinChristmas {
				skin = stage.SkinDefault
			}
			if err := ctrl.Skin.Select(context.Background(), skin, ctrl.Auth.IsLoggedIn()); err != nil {
				ctrl.Toast("切换皮肤失败："+err.Error(), "error")
				return err
			}
			effective := ctrl.Skin.Current()
			pairSceneForSkin(effective)
			if !cx.Disposed() {
				cx.Post(func() {
					if !cx.Disposed() {
						mountSkin(effective)
					}
				})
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
			return base.NavPage{
				HeaderHidden: true,
				Style:        core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: theme.Bg},
				Children:     []core.Node{renderRoute(cx, deps, route)},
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
