//go:build ios || android

package main

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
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

// attachPlatformServices wires mobile companion services on iOS/Android:
//   - Home Screen App Widget timeline synchronization (Android + iOS)
//   - Android floating companion overlay (NSGo mobile.OpenOverlay + petBubbleScheduler)
//   - Cross-platform proactive incoming calls are wired separately in app.go.
func attachPlatformServices(cx *core.Scope, rt *bootedRuntime, hub *StageStateHub, showWindow func(), navigateTo func(string), emitEvent func(string, any)) {
	if cx == nil || rt == nil {
		return
	}
	var mobileScreenCtrl *mobileScreenCommentaryController
	cx.OnHostEvent("permissions.revoked/v1", func(data any) {
		if mobileScreenCtrl != nil {
			mobileScreenCtrl.beginStop(0)
		}
		if h := rt.scopeHost; h != nil {
			h.stopMedia()
			h.revokeQuotes()
			go func() {
				_, _ = h.VideoWatchLease(0)
				_, _ = h.broker.ProbeMany(context.Background(), []string{"usage"})
				h.broker.Invalidate("revoked")
			}()
		}
	})
	cx.OnHostEvent("permissions.changed/v1", func(data any) {
		if h := rt.scopeHost; h != nil {
			select {
			case h.permissionEvents <- host.GrantState{}:
			default:
			}
		}
	})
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
		CachedCanPinFn: func(kind string) bool {
			if rt.scopeHost == nil {
				return false
			}
			return rt.scopeHost.CachedCanPinAndroidWidget(kind)
		},
		CachedCanPinStateFn: func(kind string) (bool, bool) {
			if rt.scopeHost == nil {
				return false, true
			}
			return rt.scopeHost.CachedCanPinAndroidWidgetState(kind)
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
	overlaySprites := newPetSpriteLibrary(rt.webFS)
	overlaySprites.enableWorkers(true)
	overlayCtrl := newMobilePetOverlayController(mobileOverlayControllerOptions{
		Scope:      cx,
		Sprites:    overlaySprites,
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
			Ledger:    rt.scopeHost.contacts,
			StatePath: rt.petBubbleStatePath,
			Config: func() config.PetBubblesConfig {
				return rt.sysHost.currentCaps().Fun.PetBubbles
			},
			Busy: func() bool {
				return !overlayCtrl.IsVisible() || overlayCtrl.IsMuted() || hub != nil && hub.Snapshot().IsBusyForProactive()
			},
			Focus: func() bool {
				return hub != nil && hub.Snapshot().Focus
			},
			ShowWithSlot: func(slot petBubbleSlot, text, emotion string, dur time.Duration, receipt bubbleReceipt) {
				overlayCtrl.ShowBubbleWithSlot(slot, text, emotion, dur, receipt)
			},
			InitialDelay: 5 * time.Second,
			OnLog:        diag.Callback("bubble"),
		})
		rt.petBubbles = sched
		rt.sysHost.petBubbleState = sched.Snapshot
		rt.sysHost.addOnFunChanged(sched.ReloadConfig)
		go sched.Start()
	}

	// 3. Android L0 UsageStats short-video duration watcher + L1 MediaProjection commentary.
	var nb *platform.NativeBridge
	if rt.scopeHost != nil {
		nb = rt.scopeHost.getNativeBridge()
	}
	hasAndroidHost := nb != nil && nb.HasEmbeddedHost()
	var hostCaller androidHostCaller
	if nb != nil {
		hostCaller = nb.CallHostJSONTimeout
		overlayCtrl.callHost = func(method string, payload any, timeout time.Duration, done func([]byte, error)) {
			if method != "audioBg.deactivateCapture" || rt.scopeHost == nil {
				hostCaller(method, payload, timeout, done)
				return
			}
			h := rt.scopeHost
			l, _ := h.media.Current("mic")
			if l.Owner == "native" {
				h.media.Stop(l)
			}
			go func() {
				h.audioMu.Lock()
				var err error
				if current, _ := h.media.Current("mic"); current == l && l.Owner == "native" {
					_, err = h.releaseNative(false)
				}
				h.audioMu.Unlock()
				emitEvent("media.stop", l)
				cx.Post(func() { done(nil, err) })
			}()
		}
		overlayCtrl.boundControls = hasAndroidHost
		cx.OnHostEvent("overlay.control", overlayCtrl.handleHostControl)
	}

	var ledger *contactLedger
	var profiles *profileRuntime
	if rt.scopeHost != nil {
		ledger = rt.scopeHost.contacts
		profiles = &rt.scopeHost.profiles
	}
	videoWatchCtrl := newMobileVideoWatchController(mobileVideoWatchOptions{
		Ledger:    ledger,
		Profiles:  profiles,
		Supported: hasAndroidHost,
		SupportedFn: func() bool {
			return nb != nil && nb.HasEmbeddedHost()
		},
		Config: func() config.VideoWatchConfig {
			if rt.sysHost != nil {
				return rt.sysHost.currentCaps().Fun.VideoWatch
			}
			return config.DefaultSystemCapabilities().Fun.VideoWatch
		},
		CallHost:         hostCaller,
		IsOverlayVisible: overlayCtrl.IsVisible,
		IsOverlayMuted:   overlayCtrl.IsMuted,
		IsBusy: func() bool {
			return hub != nil && hub.Snapshot().IsBusyForProactive()
		},
		ShowOverlayAlert: func(text, emotion, clipID string, dur time.Duration) {
			// Ambient reminders respect mute. Explicit capture results remain visible.
			overlayCtrl.ShowAlertBubble(text, emotion, clipID, dur, false, "/chat")
		},
		Notify: func(req host.NotifyRequest) (bool, error) {
			if rt.scopeHost == nil {
				return false, nil
			}
			if status, err := rt.scopeHost.NotificationPermission(); err != nil || (status != "granted" && status != "not-gated") {
				return false, nil
			}
			// H6: Post notification asynchronously so engine-goroutine host event
			// callbacks never self-deadlock waiting on ops.post + <-ch.
			if hub != nil {
				q := hub.localQuote("reminder", req.ID, req.Body, 5*time.Minute)
				req.Body = q.Text
				if req.Body == "" {
					req.Body = "有一条提醒"
				}
			}
			rt.scopeHost.NotifyAsync(req, func(err error) {
				diag.Warn("video", "notify_failed")
			})
			return true, nil
		},
		EmitEvent: emitEvent,
		OnLog:     diag.Callback("video"),
	})

	mobileScreenCtrl = newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Scope: cx,
		Supported: func() bool {
			return rt.scopeHost != nil && rt.scopeHost.ScreenCaptureSupported()
		},
		Enabled: func() bool {
			return rt.sysHost != nil && rt.sysHost.currentCaps().ScreenCapture.Enabled && (rt.scopeHost.broker == nil || rt.scopeHost.broker.Discoverable("screen.look"))
		},
		CaptureConfig: func() config.ScreenCaptureConfig {
			if rt.sysHost != nil {
				return rt.sysHost.currentCaps().ScreenCapture
			}
			return config.DefaultSystemCapabilities().ScreenCapture
		},
		CaptureScreen: func(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			return rt.scopeHost.CaptureScreen(ctx, req)
		},
		CallHost: hostCaller,
		IsLocalBackend: func() bool {
			if rt.srv == nil {
				return false
			}
			return rt.srv.ActiveBackendEvent().Mode == appserver.BackendModeLocal
		},
		SupportsTTS: func() bool {
			if rt.srv == nil {
				return false
			}
			return rt.srv.ActiveBackendEvent().SupportsTTS
		},
		DirectCommentary: func(ctx context.Context, dataURL, prompt string, wantTTS bool) (directCommentaryResult, error) {
			var provider config.UserConfigProvider
			if rt.providers != nil {
				provider = rt.providers
			} else if rt.sysHost != nil {
				provider = rt.sysHost.provider
			}
			return runDirectGoVisionCommentary(ctx, provider, dataURL, prompt, wantTTS)
		},
		IsOverlayMuted:        overlayCtrl.IsMuted,
		HideOverlayForCapture: overlayCtrl.prepareCapture,
		ShowOverlayBubble:     overlayCtrl.showAlertBubbleOnEngine,
		SetOverlayBusy:        overlayCtrl.SetLookBusy,
		SetOverlayProj:        overlayCtrl.SetProjectionActive,
		SyncStageSubtitle: func(text, emotion string) {
			if hub == nil {
				return
			}
			sub := strings.TrimSpace(text)
			hub.ApplyPatch(host.StageStatePayload{
				Expression: emotion,
				Subtitle:   &sub,
			})
		},
		EmitEvent:    emitEvent,
		CanPushFrame: func() bool { return rt.sysHost != nil && rt.sysHost.bridge.Load().CanPushLook() },
		OnFrameConsumed: func() {
			if rt.scopeHost != nil {
				rt.scopeHost.DropQueuedEvent("screen.lookFrame")
			}
		},
		OnLog: diag.Callback("screen"),
	})

	overlayCtrl.SetLookHandlers(
		func() {
			mobileScreenCtrl.TriggerLookOnceAsync(host.MobileScreenLookRequest{Source: "overlay"})
		},
		func() {
			mobileScreenCtrl.beginStop(0)
		},
	)

	if rt.scopeHost != nil {
		rt.scopeHost.mu.Lock()
		rt.scopeHost.transferOverlay = overlayCtrl
		rt.scopeHost.mu.Unlock()
		rt.scopeHost.SetVideoWatchController(videoWatchCtrl)
		rt.scopeHost.SetMobileScreenController(mobileScreenCtrl)
		rt.scopeHost.SetOnHostCacheUpdated(func() {
			if rt.sysHost != nil {
				rt.sysHost.emit("system.capabilities", map[string]any{"changed": true})
			}
		})
	}
	if rt.sysHost != nil {
		rt.sysHost.videoWatchFn = videoWatchCtrl.CapabilitySnapshot
		rt.sysHost.addOnFunChanged(videoWatchCtrl.SyncConfig)
		rt.sysHost.addOnFunChanged(mobileScreenCtrl.OnCapabilitiesChanged)
	}
	if nb != nil {
		nb.OnUsageStatsUpdate(videoWatchCtrl.HandleUsageUpdate)
		nb.OnUsageStatsThreshold(func(ev platform.UsageStatsThresholdEvent) {
			// H6: Dispatch off the engine goroutine so threshold handling never stalls NSGo UI ticks.
			go videoWatchCtrl.HandleUsageThreshold(ev)
		})
		// NativeBridge's legacy string callback discards epoch/released.
		cx.OnHostEvent("screen.sessionEnded", func(data any) {
			raw, err := json.Marshal(data)
			var receipt projectionReceipt
			if err == nil && json.Unmarshal(raw, &receipt) == nil && receipt.Reason != "" {
				mobileScreenCtrl.handleProjectionEnded(receipt)
			}
		})
		// Sync initial VideoWatch config and warm Android host widget/PiP caches
		// (re-running if android-host ping completes late).
		videoWatchCtrl.SyncConfig()
		if rt.scopeHost != nil {
			rt.scopeHost.WarmAndroidHostCaches()
		}
		nb.OnEmbeddedHostReady(func() {
			videoWatchCtrl.SyncConfig()
			if rt.scopeHost != nil {
				rt.scopeHost.WarmAndroidHostCaches()
			}
		})
	}
}

func platformRecoveryExit(cx *core.Scope) {
	// iOS does not let an application dismiss itself.
	if cx.Env().OS() == core.OSIOS {
		cx.ShowAlert(core.AlertConfig{Title: "退出应用", Message: "请打开应用切换器，向上轻扫 Amadeus 预览卡片。"}, nil)
		return
	}
	cx.Quit()
}
