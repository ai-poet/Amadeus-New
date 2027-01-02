package main

import (
	"math"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/updater"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

type scopeOps struct {
	online                        func() bool
	post                          func(fn func()) bool
	showNotification              func(n core.Notification, done func(bool)) error
	notificationPermission        func(done func(core.NotificationPermission))
	requestNotificationPermission func(done func(core.NotificationPermission))
	permissionStatus              func(p core.Permission, done func(core.PermissionStatus))
	requestPermission             func(p core.Permission, done func(core.PermissionStatus))
	openPermissionSettings        func(p core.Permission, done func(bool))
	overlayPermission             func(done func(core.OverlayPermission))
	requestOverlayPermission      func(done func(core.OverlayPermission))
	openURL                       func(u string, done func(bool))
	readClipboard                 func(done func(string))
	setClipboard                  func(text string) error
	keepAwake                     func(reason string, opts core.KeepAwakeOptions) func()
	trayVisible                   func() bool

	// Extended cross-platform & mobile hooks (all optional for headless unit tests).
	// deviceStatus returns the status plus an optional channel that yields
	// the 2-2 idle sample later (desktop.IdleTime answers asynchronously
	// through the engine loop, so DeviceStatus waits on it off the engine).
	deviceStatus           func(screenOnce bool) (host.DeviceStatus, <-chan float64)
	setStatusBar           func(mode string, immersive *bool)
	playHaptic             func(style string)
	dismissKeyboard        func()
	exitApp                func()
	locate                 func(done func(core.LocationFix, error))
	pickImages             func(opts core.PickOptions, done func([]core.PickedFile))
	pickFiles              func(opts core.PickFilesOptions, done func([]core.File, error))
	takePhoto              func(opts core.PhotoOptions, done func(*core.PickedFile, error))
	pickImagesSilent       func() bool
	notePickSilent         func()
	clearPickSilent        func()
	canInstallPackages     func(done func(bool))
	openInstallSettings    func(done func(bool))
	installPackage         func(path string, done func(bool, error))
	cacheDir               func() string
	screenCaptureSupported func() bool
	captureScreen          func(req host.ScreenCaptureRequest, done func(host.ScreenCaptureResult, error)) (cancel func())

	// Native NSGo updater hooks.
	updaterStaged           func() (core.UpdateCheck, string, bool)
	updaterDiscard          func()
	updaterProfile          func() string
	updaterStatus           func() updater.State
	updaterFind             func(background bool, done func(updater.Update))
	updaterLoadNotes        func(n updater.Notes, done func(string, error))
	updaterDownload         func(u updater.Update, done func(error))
	updaterInstall          func(done func(error))
	updaterInstallOnQuit    func()
	updaterSetAutoChecks    func(on bool)
	updaterSetAutoDownloads func(on bool)
	updaterSetChannel       func(channel string)
	requestRestart          func()
}

// pickSilence is the per-hostscope memory of a Linux pick that never answered.
type pickSilence struct{ flag atomic.Bool }

func (p *pickSilence) silent() bool { return p != nil && p.flag.Load() }
func (p *pickSilence) note() {
	if p != nil {
		p.flag.Store(true)
	}
}
func (p *pickSilence) clear() {
	if p != nil {
		p.flag.Store(false)
	}
}

// opsFromScopeFor is opsFromScope bound to the ScopeHost whose capability
// snapshot gates the 2-2 screen awareness reading (nil keeps it off).
func opsFromScopeFor(cx *core.Scope, scopeHost *ScopeHost, trayVisible func() bool) scopeOps {
	silence := &pickSilence{}
	return scopeOps{
		pickImagesSilent: silence.silent,
		notePickSilent:   silence.note,
		clearPickSilent:  silence.clear,
		post: func(fn func()) bool {
			if cx == nil || cx.Disposed() {
				return false
			}
			cx.Post(fn)
			return true
		},
		showNotification: cx.ShowNotification,
		notificationPermission: func(done func(core.NotificationPermission)) {
			cx.NotificationPermission(done)
		},
		requestNotificationPermission: func(done func(core.NotificationPermission)) {
			cx.RequestNotificationPermission(done)
		},
		permissionStatus: func(p core.Permission, done func(core.PermissionStatus)) {
			cx.PermissionStatus(p, done)
		},
		requestPermission: func(p core.Permission, done func(core.PermissionStatus)) {
			cx.RequestPermission(p, done)
		},
		openPermissionSettings: func(p core.Permission, done func(bool)) {
			cx.OpenPermissionSettings(p, done)
		},
		overlayPermission: func(done func(core.OverlayPermission)) {
			mobile.OverlayPermission(cx, done)
		},
		requestOverlayPermission: func(done func(core.OverlayPermission)) {
			mobile.RequestOverlayPermission(cx, done)
		},
		online: func() bool { return cx.Env().Network().Online },
		openURL: func(u string, done func(bool)) {
			cx.OpenURL(u, done)
		},
		readClipboard: func(done func(string)) {
			cx.ReadClipboard(done)
		},
		setClipboard: func(text string) error {
			cx.SetClipboard(text)
			return nil
		},
		keepAwake: func(reason string, opts core.KeepAwakeOptions) func() {
			return cx.KeepAwake(reason, opts)
		},
		trayVisible: trayVisible,

		deviceStatus: func(screenOnce bool) (host.DeviceStatus, <-chan float64) {
			env := cx.Env()
			// 2-2 看屏轻量版：只有 fun.screenAware.enabled 且启动开关都开时才
			// 读一次前台应用/空闲时长；否则为 nil（不调用任何 NSGo API）。
			var screen *host.ForegroundStatus
			var idleCh <-chan float64
			if screenOnce && scopeHost != nil {
				screen, idleCh = scopeHost.ScreenAwareDeviceStatus(cx)
			}
			bat := env.Battery()
			var batPct *int
			if bat.Level >= 0 && bat.Level <= 1 {
				pct := int(math.Round(float64(bat.Level) * 100))
				batPct = &pct
			}
			var charging *bool
			if bat.State != core.BatteryUnknown {
				ch := bat.State == core.BatteryCharging || bat.State == core.BatteryFull
				charging = &ch
			}
			net := env.Network()
			netType := "offline"
			if net.Online {
				if net.Expensive {
					netType = "cellular"
				} else {
					netType = "wifi"
				}
			}
			sa := env.SafeArea()
			return host.DeviceStatus{
				Platform:   host.CurrentPlatform(),
				Model:      env.DeviceModel(),
				DeviceName: env.DeviceName(),
				OSVersion:  runtime.GOOS,
				Battery:    batPct,
				Charging:   charging,
				Connected:  net.Online,
				Network:    netType,
				Metered:    net.Expensive,
				Foreground: env.Lifecycle() == core.LifecycleActive,
				SafeArea: &host.EdgesPx{
					Top:    float32(sa.Top),
					Right:  float32(sa.Right),
					Bottom: float32(sa.Bottom),
					Left:   float32(sa.Left),
				},
				Screen: screen,
			}, idleCh
		},
		setStatusBar: func(mode string, immersive *bool) {
			patch := core.StatusBarSetting{}
			switch mode {
			case "dark-surface":
				patch.Foreground = core.StatusBarLight
			case "light-surface":
				patch.Foreground = core.StatusBarDark
			}
			if immersive != nil {
				mobile.Immersive(cx, *immersive)
			}
			if patch.Foreground != core.StatusBarInherit {
				cx.SetStatusBar(patch)
			}
		},
		playHaptic: func(style string) {
			var h mobile.Haptic
			switch strings.ToLower(style) {
			case "light":
				h = core.HapticLight
			case "heavy":
				h = core.HapticHeavy
			case "success":
				h = core.HapticSuccess
			case "warning":
				h = core.HapticWarning
			case "error":
				h = core.HapticError
			case "selection":
				h = core.HapticSelection
			default:
				h = core.HapticMedium
			}
			mobile.PlayHaptic(cx, h)
		},
		dismissKeyboard: func() {
			cx.DismissKeyboard()
		},
		exitApp: func() {
			mobile.ExitApp(cx)
		},
		locate: func(done func(core.LocationFix, error)) {
			_, err := cx.Locate(core.LocationOptions{
				Timeout: 10 * time.Second,
				MaxAge:  5 * time.Minute,
			}, done)
			if err != nil {
				done(core.LocationFix{}, err)
			}
		},
		pickImages: func(opts core.PickOptions, done func([]core.PickedFile)) {
			cx.PickImages(opts, done)
		},
		pickFiles: func(opts core.PickFilesOptions, done func([]core.File, error)) {
			cx.PickFiles(opts, done)
		},
		takePhoto: func(opts core.PhotoOptions, done func(*core.PickedFile, error)) {
			cx.TakePhoto(opts, done)
		},
		canInstallPackages: func(done func(bool)) {
			mobile.CanInstallPackages(cx, done)
		},
		openInstallSettings: func(done func(bool)) {
			mobile.OpenInstallSettings(cx, done)
		},
		installPackage: func(path string, done func(bool, error)) {
			mobile.InstallPackage(cx, path, done)
		},
		cacheDir: func() string {
			return cx.CacheDir()
		},
		screenCaptureSupported: func() bool {
			if runtime.GOOS == "android" && scopeHost != nil {
				return scopeHost.HasAndroidHost() || platformScreenCaptureSupported(cx)
			}
			return platformScreenCaptureSupported(cx)
		},
		captureScreen: func(req host.ScreenCaptureRequest, done func(host.ScreenCaptureResult, error)) (cancel func()) {
			return startPlatformScreenCapture(scopeHost, cx, req, done)
		},

		updaterStaged: func() (core.UpdateCheck, string, bool) { return core.StagedUpdate(cx) },
		updaterDiscard: func() {
			_, path, ok := core.StagedUpdate(cx)
			core.DiscardStagedUpdate(cx)
			if ok && path != "" {
				_ = os.Remove(path)
			}
		},
		updaterProfile: func() string {
			if s := scopeHost.profiles.current.Load(); s != nil {
				return s.alias
			}
			return ""
		},
		updaterStatus: func() updater.State {
			return updater.Status(cx)
		},
		updaterFind: func(background bool, done func(updater.Update)) {
			nativeUpdates.setChannel(updater.Status(cx).Channel)
			updater.Find(cx, background, func(u updater.Update) {
				if u.Err != nil {
					u.Err = errUpdatePolicy
				}
				done(u)
			})
		},
		updaterLoadNotes: func(n updater.Notes, done func(string, error)) {
			updater.LoadNotes(cx, n, done)
		},
		updaterDownload: func(u updater.Update, done func(error)) {
			updater.Download(cx, u, done)
		},
		updaterInstall: func(done func(error)) {
			updater.Install(cx, done)
		},
		updaterInstallOnQuit: func() {
			updater.InstallOnQuit(cx)
		},
		updaterSetAutoChecks: func(on bool) {
			updater.SetAutomaticChecks(cx, on)
		},
		updaterSetAutoDownloads: func(on bool) {
			updater.SetAutomaticDownloads(cx, on)
		},
		updaterSetChannel: func(channel string) {
			nativeUpdates.setChannel(channel)
			updater.SetChannel(cx, channel)
		},
		requestRestart: func() {
			cx.RequestRestart()
		},
	}
}

// ScopeHost bridges host.Backend (and optional Device/MediaPicker/AppUpdate/AndroidHost
