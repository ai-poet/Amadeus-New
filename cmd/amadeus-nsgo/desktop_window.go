//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"encoding/json"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

const windowFrameStorageKey = "desktop.window.frame.v1"

type persistedWindowFrame struct {
	X      float32 `json:"x"`
	Y      float32 `json:"y"`
	Width  float32 `json:"width"`
	Height float32 `json:"height"`
}

// defaultDataRoot returns "" on desktop so ~/.amadeus/config.json and
// ~/.amadeus/reminders.json stay the default locations.
func defaultDataRoot(_ *core.Scope) string { return "" }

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
			if json.Unmarshal([]byte(raw), &f) == nil && f.Width >= 320 && f.Height >= 480 {
				desktop.SetMainWindowFrame(cx, desktop.WindowFrame{
					X:      core.Points(f.X),
					Y:      core.Points(f.Y),
					Move:   true,
					Width:  core.Points(f.Width),
					Height: core.Points(f.Height),
				})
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
			if frame.Width >= 320 && frame.Height >= 480 {
				if raw, err := json.Marshal(persistedWindowFrame{
					X:      float32(frame.X),
					Y:      float32(frame.Y),
					Width:  float32(frame.Width),
					Height: float32(frame.Height),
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
