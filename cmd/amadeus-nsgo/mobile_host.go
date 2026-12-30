//go:build ios || android

package main

import (
	"log"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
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

func platformPetSupported(cx *core.Scope) bool {
	if cx != nil && cx.Env().OS() == core.OSAndroid {
		return true
	}
	return runtime.GOOS == "android"
}

// attachDesktopServices wires mobile companion services on iOS/Android:
//   - Home Screen App Widget timeline synchronization (Android + iOS)
//   - Android floating companion overlay (NSGo mobile.OpenOverlay + petBubbleScheduler)
//   - Cross-platform proactive incoming calls are wired separately in app.go.
func attachDesktopServices(cx *core.Scope, rt *bootedRuntime, hub *StageStateHub, showWindow func(), navigateTo func(string), emitEvent func(string, any)) {
	if cx == nil || rt == nil {
		return
	}
	sharedSprites := newPetSpriteLibrary(rt.webFS)

	// 1. Home Screen App Widget controller (Android AppWidget + iOS WidgetKit).
	widgetCtrl := newMobileWidgetController(mobileWidgetControllerOptions{
		Scope:   cx,
		Sprites: sharedSprites,
		Hub:     hub,
		CanPinFn: func(kind string) bool {
			if rt.scopeHost == nil {
				return false
			}
			return rt.scopeHost.CanPinAndroidWidget(kind)
		},
		PinFn: func(kind string) (host.WidgetPinResult, error) {
			if rt.scopeHost == nil {
				return host.WidgetPinResult{Supported: false, Kind: kind, Reason: "宿主桥未就绪"}, nil
			}
			return rt.scopeHost.PinAndroidWidget(kind)
		},
	})
	if rt.scopeHost != nil && widgetCtrl != nil {
		rt.scopeHost.SetWidgetController(widgetCtrl)
	}
	if rt.sysHost != nil && widgetCtrl != nil {
		rt.sysHost.widgetStatusFn = widgetCtrl.CapabilitySnapshot
	}

	// 2. Android floating companion overlay (NSGo mobile.OpenOverlay).
	if !platformPetSupported(cx) {
		return
	}
	showHostFront := func() {
		if showWindow != nil {
			showWindow()
		}
		if rt.scopeHost != nil {
			if nb := rt.scopeHost.getNativeBridge(); nb != nil {
				nb.BringHostToFront()
			}
		}
	}
	overlayCtrl := newMobilePetOverlayController(mobileOverlayControllerOptions{
		Scope:      cx,
		Sprites:    sharedSprites,
		Hub:        hub,
		ShowMain:   showHostFront,
		NavigateTo: navigateTo,
		EmitEvent:  emitEvent,
		OnActiveChange: func(active bool) {
			if rt.scopeHost != nil {
				if nb := rt.scopeHost.getNativeBridge(); nb != nil {
					nb.SetOverlayActive(active)
				}
			}
		},
		OnCapsChanged: func() {
			if rt.sysHost != nil {
				rt.sysHost.emit("system.capabilities", map[string]any{"changed": true})
			}
		},
	})
	if overlayCtrl == nil {
		return
	}
	if rt.scopeHost != nil {
		rt.scopeHost.SetPetController(overlayCtrl.Control)
	}
	if rt.sysHost != nil {
		rt.sysHost.petStatusFn = overlayCtrl.CapabilitySnapshot
		sched := newPetBubbleScheduler(petBubbleOptions{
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
				overlayCtrl.ShowBubbleWithSlot(slot, text, emotion, dur)
			},
			InitialDelay: 5 * time.Second,
			OnLog:        log.Printf,
		})
		rt.petBubbles = sched
		rt.sysHost.petBubbleState = sched.Snapshot
		rt.sysHost.addOnFunChanged(sched.ReloadConfig)
		go sched.Start()
	}
}
