//go:build ios || android

package main

import (
	"runtime"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func platformWindowOptions() []nsgo.Option {
	return nil
}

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

func platformPetSupported(_ *core.Scope) bool { return false }

// attachDesktopServices is a no-op on mobile because transparent pet windows,
// desktop bubbles, and global hotkeys are desktop-only. Cross-platform services
// such as "她主动来电" (attachProactiveCallService) are wired in app.go.
func attachDesktopServices(_ *core.Scope, _ *bootedRuntime, _ *StageStateHub, _ func(), _ func(string), _ func(string, any)) {
}
