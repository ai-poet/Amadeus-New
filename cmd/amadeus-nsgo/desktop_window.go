//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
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
	if rt.scopeHost != nil && petCtrl != nil {
		rt.scopeHost.SetPetController(petCtrl.Control)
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

	menuMgr := setupDesktopMenuAndHotKeys(cx, petCtrl, showWindow, navigateTo)
	if rt.scopeHost != nil && menuMgr != nil {
		rt.scopeHost.SetHotKeyController(menuMgr.UpdateHotKey)
	}
	if rt.sysHost != nil && menuMgr != nil {
		rt.sysHost.hotkeysFn = menuMgr.Capabilities
	}
}
