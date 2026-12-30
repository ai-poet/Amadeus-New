//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"log"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

const windowFrameStorageKey = "desktop.window.frame.v2"

type persistedWindowFrame struct {
	X         float32 `json:"x"`
	Y         float32 `json:"y"`
	Width     float32 `json:"width"`
	Height    float32 `json:"height"`
	Maximized bool    `json:"maximized,omitempty"`
}

func platformWindowOptions() []nsgo.Option {
	return []nsgo.Option{
		nsgo.WindowSize(1080, 720),
		nsgo.WindowConstraints(core.WindowConstraints{
			MinWidth:  420,
			MinHeight: 620,
		}),
	}
}

// defaultDataRoot returns "" on desktop so ~/.amadeus/config.json and
// ~/.amadeus/reminders.json stay the default locations.
func defaultDataRoot(_ *core.Scope) string { return "" }

var desktopPetTrayHooks struct {
	togglePet      atomic.Pointer[func()]
	unlockPet      atomic.Pointer[func()]
	isPetVisible   atomic.Pointer[func() bool]
	isPetClickLock atomic.Pointer[func() bool]
}

// attachPlatformChrome configures desktop tray, window placement persistence,
// and hide-on-close behavior. Returns showWindow callback.
func attachPlatformChrome(cx *core.Scope, noTray bool, navigateTo func(string), _ func(), trayOK *atomic.Bool) func() {
	showWindow := func() {
		if w := cx.MainWindow(); w != nil {
			w.Show()
			w.Focus()
		}
	}

	if desktop.CanPlaceWindows(cx) {
		if raw, ok := cx.Storage().GetItem(windowFrameStorageKey); ok && raw != "" {
			var f persistedWindowFrame
			if json.Unmarshal([]byte(raw), &f) == nil && f.Width >= 420 && f.Height >= 620 {
				desktop.SetMainWindowFrame(cx, desktop.WindowFrame{
					X:      core.Points(f.X),
					Y:      core.Points(f.Y),
					Move:   true,
					Width:  core.Points(f.Width),
					Height: core.Points(f.Height),
				})
				if f.Maximized {
					desktop.SetMainWindowMaximized(cx, true)
				}
			}
		}
	}

	var tray *desktop.Tray
	if !noTray {
		tray = setupTray(cx, showWindow, navigateTo)
	}
	if tray != nil {
		cx.Effect(func() {
			trayOK.Store(tray.Visible())
		})
	} else {
		trayOK.Store(false)
	}

	if w := cx.MainWindow(); w != nil {
		w.OnClosing(cx, func(c *core.WindowClosing) {
			frame := desktop.Frame(cx)
			if frame.Width >= 420 && frame.Height >= 620 {
				if raw, err := json.Marshal(persistedWindowFrame{
					X:         float32(frame.X),
					Y:         float32(frame.Y),
					Width:     float32(frame.Width),
					Height:    float32(frame.Height),
					Maximized: desktop.Maximized(cx),
				}); err == nil {
					_ = cx.Storage().SetItem(windowFrameStorageKey, string(raw))
				}
			}
			if !noTray && tray != nil && tray.Visible() {
				c.Cancel()
				w.Hide()
			}
		})
	}

	return showWindow
}

func platformPetSupported(cx *core.Scope) bool {
	if cx == nil {
		return false
	}
	return desktop.Capabilities(cx).Transparent
}

func attachDesktopServices(cx *core.Scope, rt *bootedRuntime, hub *StageStateHub, showWindow func(), navigateTo func(string), emitEvent func(string, any)) {
	if cx == nil || rt == nil {
		return
	}
	petCtrl := newDesktopPetController(cx, rt.webFS, hub, showWindow, navigateTo, emitEvent)
	if petCtrl != nil && rt.url != "" {
		// 桌宠对话态（/pet-chat 专页）的 WebView 地址：同一套内嵌前端。
		petCtrl.setChatPageURL(rt.url)
	}
	if petCtrl != nil && rt.sysHost != nil {
		// 2-3 桌宠手势开关：fun.petGestures.enabled=false 时右键菜单不出现手势项。
		petCtrl.funCaps = func() config.FunConfig {
			return rt.sysHost.currentCaps().Fun
		}
	}
	if rt.scopeHost != nil && petCtrl != nil {
		rt.scopeHost.SetPetController(petCtrl.Control)
		rt.scopeHost.SetPetHandHandler(petCtrl.HandleHandRequest)
	}
	if rt.sysHost != nil && petCtrl != nil {
		rt.sysHost.petStatusFn = petCtrl.CapabilitySnapshot
	}
	if petCtrl != nil {
		toggleFn := func() { _ = petCtrl.Toggle() }
		unlockFn := func() { petCtrl.SetClickThroughLocked(false) }
		visFn := func() bool { return petCtrl.Status().Visible }
		lockFn := func() bool { return petCtrl.Status().ClickThroughLocked }
		desktopPetTrayHooks.togglePet.Store(&toggleFn)
		desktopPetTrayHooks.unlockPet.Store(&unlockFn)
		desktopPetTrayHooks.isPetVisible.Store(&visFn)
		desktopPetTrayHooks.isPetClickLock.Store(&lockFn)
	}

	var sched *petBubbleScheduler
	if petCtrl != nil && rt.sysHost != nil {
		sched = newPetBubbleScheduler(petBubbleOptions{
			StatePath: rt.petBubbleStatePath,
			Config: func() config.PetBubblesConfig {
				return rt.sysHost.currentCaps().Fun.PetBubbles
			},
			Busy: func() bool {
				return hub != nil && hub.Snapshot().IsBusyForProactive()
			},
			Focus: func() bool {
				return hub != nil && hub.Snapshot().Focus
			},
			ShowWithSlot: func(slot petBubbleSlot, text, emotion string, dur time.Duration) {
				petCtrl.showLocalBubbleWithSlot(slot, text, emotion, dur)
			},
			InitialDelay: 3 * time.Second,
			OnLog:        log.Printf,
		})
		rt.petBubbles = sched
		rt.sysHost.petBubbleState = sched.Snapshot
		go sched.Start()
	}

	if rt.sysHost != nil {
		// 2-1 她主动来电：每天在可打扰时段里随机一个时刻打来（通知 / 舞台来电卡片）。
		callSched := newPetCallScheduler(petCallOptions{
			StatePath: rt.petCallStatePath,
			Config: func() config.CallMeConfig {
				return rt.sysHost.currentCaps().Fun.CallMe
			},
			QuietHours: func() string {
				return rt.sysHost.currentCaps().Fun.PetBubbles.QuietHours
			},
			Busy: func() bool {
				return hub != nil && hub.Snapshot().IsBusyForProactive()
			},
			Focus: func() bool {
				return hub != nil && hub.Snapshot().Focus
			},
			AgentName: rt.agentNameFn,
			Fire: func(n petCallNotice) error {
				return deliverPetCall(cx, hub, emitEvent, n)
			},
			OnLog: log.Printf,
		})
		rt.petCalls = callSched
		rt.sysHost.petCallState = callSched.Snapshot
		rt.sysHost.onFunChanged = func() {
			if sched != nil {
				sched.ReloadConfig()
			}
			callSched.ReloadConfig()
		}
		go callSched.Start()
	}

	var onHKState func()
	if rt.sysHost != nil {
		onHKState = func() {
			rt.sysHost.emit("system.capabilities", map[string]any{"changed": true})
		}
	}
	menuMgr := setupDesktopMenuAndHotKeys(cx, petCtrl, showWindow, navigateTo, emitEvent, onHKState)
	if rt.scopeHost != nil && menuMgr != nil {
		rt.scopeHost.SetHotKeyController(menuMgr.UpdateHotKey)
	}
	if rt.sysHost != nil && menuMgr != nil {
		rt.sysHost.hotkeysFn = menuMgr.Capabilities
	}
}
