//go:build ios || android

package main

import (
	"runtime"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
)

// defaultDataRoot returns cx.DataDir() on iOS and Android because
// os.UserHomeDir() either fails (Android) or points to a non-writable sandbox root (iOS).
func defaultDataRoot(cx *core.Scope) string {
	if cx == nil {
		return ""
	}
	return cx.DataDir()
}

// attachPlatformChrome configures mobile status bar styling and Android back-button
// interception, delegating back handling to the Vue router via app.backButton.
func attachPlatformChrome(cx *core.Scope, _ bool, _ func(string), onBack func(), trayOK *atomic.Bool) func() {
	trayOK.Store(false)
	if cx != nil {
		cx.SetStatusBar(core.StatusBarSetting{
			Foreground: core.StatusBarLight,
		})
		if runtime.GOOS == "android" && onBack != nil {
			cx.OnBackPress(func() bool {
				onBack()
				return true
			})
		}
	}
	return func() {}
}
