package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/updater"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

const (
	uiCallTimeout          = 5 * time.Second
	permissionCallTimeout  = 120 * time.Second
	interactiveCallTimeout = 5 * time.Minute
	locationCallTimeout    = 15 * time.Second
)

// hostPickTargetOS allows unit tests to simulate non-Linux (e.g. android) vs Linux
// desktop file-chooser wait behavior without changing runtime.GOOS.
var hostPickTargetOS = func() string { return runtime.GOOS }

// hostPermissionWait is the interactive wait budget for OS runtime permission
// prompts (microphone/camera/location/notifications; M12). Variable for tests.
var hostPermissionWait = permissionCallTimeout

// hostPickAnswerWait: how long a Linux desktop pick may go without any answer
// before we assume the chooser never opened (Linux session with no
// xdg-desktop-portal and no GTK GSettings schema: GtkFileDialog builds nothing
// and nobody cancels). Only used on Linux; mobile/macOS/Windows use
// interactiveCallTimeout so users browsing photos >4s are never rejected (H7).
var hostPickAnswerWait = 4 * time.Second

// noFileChooserMessage matches NSGo's core.ErrNoFileChooser wording so the
// frontend can tell "no chooser on this session" from a real failure.
const noFileChooserMessage = "no file chooser: no desktop portal and GTK's GSettings schemas are not installed"

type capabilitiesState struct {
	revision uint64
	caps     config.SystemCapabilities
}

func newCapabilitiesState(caps config.SystemCapabilities, prev uint64) *capabilitiesState {
	return &capabilitiesState{revision: prev + 1, caps: caps}
}

func mapNotificationPermission(p core.NotificationPermission) string {
	switch p {
	case core.NotificationsGranted:
		return "granted"
	case core.NotificationsDenied:
		return "denied"
	case core.NotificationsNotAsked:
		return "not-asked"
	case core.NotificationsUnavailable:
		return "unavailable"
	default:
		return "unknown"
	}
}

func mapPermissionStatus(s core.PermissionStatus) string {
	switch s {
	case core.PermissionNotAsked:
		return "not-asked"
	case core.PermissionGranted:
		return "granted"
	case core.PermissionLimited:
		return "limited"
	case core.PermissionDenied:
		return "denied"
	case core.PermissionNotGated:
		return "not-gated"
	case core.PermissionUnavailable:
		return "unavailable"
	default:
		return "unknown"
	}
}

func mapPermissionName(name string) (core.Permission, bool) {
	switch name {
	case "microphone":
		return core.PermissionMicrophone, true
	case "camera":
		return core.PermissionCamera, true
	case "notifications":
		return core.PermissionNotifications, true
	case "location":
		return core.PermissionLocation, true
	case "screenRecording":
		return core.PermissionScreenRecording, true
	case "accessibility":
		return core.PermissionAccessibility, true
	case "inputMonitoring":
		return core.PermissionInputMonitoring, true
	default:
		return "", false
	}
}

var allPermissionNames = []string{
	"microphone",
	"camera",
	"notifications",
	"location",
	"screenRecording",
	"accessibility",
	"inputMonitoring",
}

// scopeOps isolates NSGo *core.Scope calls behind plain function hooks so
// ScopeHost logic can be unit tested headlessly.
type scopeOps struct {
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
	deviceStatus        func() (host.DeviceStatus, <-chan float64)
	setStatusBar        func(mode string, immersive *bool)
	playHaptic          func(style string)
	dismissKeyboard     func()
	exitApp             func()
	locate              func(done func(core.LocationFix, error))
	pickImages          func(opts core.PickOptions, done func([]core.PickedFile))
	pickFiles           func(opts core.PickFilesOptions, done func([]core.File, error))
	takePhoto           func(opts core.PhotoOptions, done func(*core.PickedFile, error))
	pickImagesSilent    func() bool
	notePickSilent      func()
	clearPickSilent     func()
	canInstallPackages     func(done func(bool))
	openInstallSettings    func(done func(bool))
	installPackage         func(path string, done func(bool, error))
	cacheDir               func() string
	screenCaptureSupported func() bool
	captureScreen          func(req host.ScreenCaptureRequest, done func(host.ScreenCaptureResult, error)) (cancel func())

	// Native NSGo updater hooks.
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

func opsFromScope(cx *core.Scope, trayVisible func() bool) scopeOps {
	return opsFromScopeFor(cx, nil, trayVisible)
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

		deviceStatus: func() (host.DeviceStatus, <-chan float64) {
			env := cx.Env()
			// 2-2 看屏轻量版：只有 fun.screenAware.enabled 且启动开关都开时才
			// 读一次前台应用/空闲时长；否则为 nil（不调用任何 NSGo API）。
			var screen *host.ForegroundStatus
			var idleCh <-chan float64
			if scopeHost != nil {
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

		updaterStatus: func() updater.State {
			return updater.Status(cx)
		},
		updaterFind: func(background bool, done func(updater.Update)) {
			updater.Find(cx, background, done)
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
			updater.SetChannel(cx, channel)
		},
		requestRestart: func() {
			cx.RequestRestart()
		},
	}
}

// ScopeHost bridges host.Backend (and optional Device/MediaPicker/AppUpdate/AndroidHost
// extensions) onto the NSGo engine goroutine via Post.
type ScopeHost struct {
	mu           sync.RWMutex
	ops          *scopeOps
	perms        map[string]string
	release      func()
	timeout      time.Duration
	picked       *appserver.PickedStore
	nativeBridge *platform.NativeBridge
	capsFn       func() host.CapabilitiesSnapshot
	stageHub     *StageStateHub
	petControlFn func(host.PetControlRequest) (host.PetStatus, error)
	petHandFn    func(host.PetHandRequest) (host.PetHandResult, error)
	hotKeyFn         func(host.HotKeyUpdateRequest) ([]host.HotKeyCap, error)
	widgetCtrl       *mobileWidgetController
	videoWatchCtrl   *mobileVideoWatchController
	mobileScreenCtrl *mobileScreenCommentaryController
	dropQueuedEvent  func(event string)
	lastFoundUpdate  *updater.Update

	pipCached          bool
	pipCache           host.PipStatusResult
	pipRefreshing      atomic.Bool
	canPinCheckedAt    time.Time
	canPinKind         string
	canPinCached       bool
	canPinRefreshing   atomic.Bool
	onHostCacheUpdated func()
}

var (
	_ host.Backend             = (*ScopeHost)(nil)
	_ host.DeviceBackend       = (*ScopeHost)(nil)
	_ host.MediaPickerBackend  = (*ScopeHost)(nil)
	_ host.AppUpdateBackend     = (*ScopeHost)(nil)
	_ host.NativeUpdaterBackend = (*ScopeHost)(nil)
	_ host.AndroidHostBackend  = (*ScopeHost)(nil)
	_ host.StageSyncBackend    = (*ScopeHost)(nil)
	_ host.PetControlBackend   = (*ScopeHost)(nil)
	_ host.PetHandBackend      = (*ScopeHost)(nil)
	_ host.HotKeyBackend       = (*ScopeHost)(nil)
	_ host.OverlayBackend      = (*ScopeHost)(nil)
	_ host.WidgetBackend       = (*ScopeHost)(nil)
	_ host.PipBackend          = (*ScopeHost)(nil)
	_ host.VideoWatchBackend   = (*ScopeHost)(nil)
	_ host.MobileScreenBackend = (*ScopeHost)(nil)
)

func newScopeHost(capsFn func() host.CapabilitiesSnapshot) *ScopeHost {
	perms := make(map[string]string, len(allPermissionNames))
	for _, name := range allPermissionNames {
		perms[name] = "unknown"
	}
	return &ScopeHost{
		perms:   perms,
		timeout: uiCallTimeout,
		capsFn:  capsFn,
	}
}

func (h *ScopeHost) Attach(ops scopeOps) {
	h.mu.Lock()
	h.ops = &ops
	h.mu.Unlock()
	go h.RefreshPermissions()
}

func (h *ScopeHost) SetPickedStore(store *appserver.PickedStore) {
	h.mu.Lock()
	h.picked = store
	h.mu.Unlock()
}

func (h *ScopeHost) SetNativeBridge(nb *platform.NativeBridge) {
	h.mu.Lock()
	h.nativeBridge = nb
	h.mu.Unlock()
}

func (h *ScopeHost) SetStageHub(hub *StageStateHub) {
	h.mu.Lock()
	h.stageHub = hub
	h.mu.Unlock()
}

// screenAwareDeviceStatus is the 2-2 reading attached to DeviceStatus.Screen:
// nil unless fun.screenAware.enabled AND the -screen-aware launch switch are
// both on. Defined on every platform (non-desktop builds always return nil).
func (h *ScopeHost) screenAwareCapsEnabled() bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	fn := h.capsFn
	h.mu.RUnlock()
	if fn == nil {
		return false
	}
	snap := fn()
	if snap.Capabilities.Fun == nil {
		return false
	}
	return snap.Capabilities.Fun.ScreenAware.Enabled
}

func (h *ScopeHost) SetPetController(fn func(host.PetControlRequest) (host.PetStatus, error)) {
	h.mu.Lock()
	h.petControlFn = fn
	h.mu.Unlock()
}

func (h *ScopeHost) SetPetHandHandler(fn func(host.PetHandRequest) (host.PetHandResult, error)) {
	h.mu.Lock()
	h.petHandFn = fn
	h.mu.Unlock()
}

func (h *ScopeHost) SetHotKeyController(fn func(host.HotKeyUpdateRequest) ([]host.HotKeyCap, error)) {
	h.mu.Lock()
	h.hotKeyFn = fn
	h.mu.Unlock()
}

func (h *ScopeHost) SetWidgetController(ctrl *mobileWidgetController) {
	h.mu.Lock()
	h.widgetCtrl = ctrl
	h.mu.Unlock()
}

func (h *ScopeHost) SetVideoWatchController(ctrl *mobileVideoWatchController) {
	h.mu.Lock()
	h.videoWatchCtrl = ctrl
	h.mu.Unlock()
}

func (h *ScopeHost) SetMobileScreenController(ctrl *mobileScreenCommentaryController) {
	h.mu.Lock()
	h.mobileScreenCtrl = ctrl
	h.mu.Unlock()
}

func (h *ScopeHost) SetDropQueuedEvent(fn func(event string)) {
	h.mu.Lock()
	h.dropQueuedEvent = fn
	h.mu.Unlock()
}

func (h *ScopeHost) DropQueuedEvent(event string) {
	h.mu.RLock()
	fn := h.dropQueuedEvent
	h.mu.RUnlock()
	if fn != nil {
		fn(event)
	}
}

func (h *ScopeHost) UpdateHotKey(req host.HotKeyUpdateRequest) ([]host.HotKeyCap, error) {
	h.mu.RLock()
	fn := h.hotKeyFn
	h.mu.RUnlock()
	if fn == nil {
		return nil, errors.New("global hotkeys unavailable")
	}
	return fn(req)
}

func (h *ScopeHost) SyncStageState(payload host.StageStatePayload) error {
	h.mu.RLock()
	hub := h.stageHub
	h.mu.RUnlock()
	if hub != nil {
		hub.ApplyPatch(payload)
	}
	return nil
}

func (h *ScopeHost) ControlPet(req host.PetControlRequest) (host.PetStatus, error) {
	h.mu.RLock()
	fn := h.petControlFn
	h.mu.RUnlock()
	if fn == nil {
		return host.PetStatus{Supported: false, Reason: "当前平台不支持透明桌宠"}, nil
	}
	if strings.EqualFold(strings.TrimSpace(req.Action), host.PetControlActionBubble) {
		if req.Text == nil || strings.TrimSpace(*req.Text) == "" {
			return host.PetStatus{}, errors.New("bubble text is required")
		}
	}
	return fn(req)
}

func (h *ScopeHost) HandlePetHand(req host.PetHandRequest) (host.PetHandResult, error) {
	h.mu.RLock()
	fn := h.petHandFn
	h.mu.RUnlock()
	if fn == nil {
		return host.PetHandResult{Accepted: false, Reason: "当前平台不支持透明桌宠"}, nil
	}
	return fn(req)
}

func (h *ScopeHost) getOps() (*scopeOps, error) {
	h.mu.RLock()
	ops := h.ops
	h.mu.RUnlock()
	if ops == nil || ops.post == nil {
		return nil, errors.New("host scope not attached")
	}
	return ops, nil
}

func (h *ScopeHost) getPickedStore() (*appserver.PickedStore, error) {
	h.mu.RLock()
	p := h.picked
	h.mu.RUnlock()
	if p == nil {
		return nil, errors.New("picked file store unavailable")
	}
	return p, nil
}

func (h *ScopeHost) getNativeBridge() *platform.NativeBridge {
	h.mu.RLock()
	nb := h.nativeBridge
	h.mu.RUnlock()
	return nb
}

func (h *ScopeHost) setCachedPerm(name, status string) {
	h.mu.Lock()
	h.perms[name] = status
	h.mu.Unlock()
}

func (h *ScopeHost) CachedPermissions() map[string]string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]string, len(h.perms))
	for k, v := range h.perms {
		out[k] = v
	}
	return out
}

func (h *ScopeHost) TrayVisible() bool {
	h.mu.RLock()
	ops := h.ops
	h.mu.RUnlock()
	if ops != nil && ops.trayVisible != nil {
		return ops.trayVisible()
	}
	return false
}

func (h *ScopeHost) RefreshPermissions() {
	if st, err := h.NotificationPermission(); err == nil {
		h.setCachedPerm("notifications", st)
	}
	for _, name := range allPermissionNames {
		if name == "notifications" {
			continue
		}
		if st, err := h.PermissionStatus(name); err == nil {
			h.setCachedPerm(name, st)
		}
	}
}

func buildCoreNotification(req host.NotifyRequest) core.Notification {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = "amadeus:notify"
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Amadeus"
	}
	n := core.Notification{
		ID:     id,
		Title:  title,
		Body:   req.Body,
		Silent: req.Silent,
	}
	if !req.Silent {
		n.Sound = core.NotificationSound{Name: sanitizeSoundName(req.SoundName)}
	}
	return n
}

func (h *ScopeHost) Notify(req host.NotifyRequest) (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	n := buildCoreNotification(req)
	type res struct {
		shown bool
		err   error
	}
	ch := make(chan res, 1)
	posted := ops.post(func() {
		err := ops.showNotification(n, func(shown bool) {
			ch <- res{shown: shown}
		})
		if err != nil {
			ch <- res{err: err}
		}
	})
	if !posted {
		return false, errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return false, r.err
		}
		if !r.shown {
			return false, errors.New("notification was not shown (system refused or notification service unavailable)")
		}
		return true, nil
	case <-time.After(h.timeout):
		return false, errors.New("notify timed out")
	}
}

// NotifyAsync posts a native notification onto the engine goroutine without
// blocking the caller on ops.post + <-ch (H6: safe from cx.OnHostEvent callbacks).
func (h *ScopeHost) NotifyAsync(req host.NotifyRequest, onErr func(error)) {
	ops, err := h.getOps()
	if err != nil {
		if onErr != nil {
			onErr(err)
		}
		return
	}
	n := buildCoreNotification(req)
	posted := ops.post(func() {
		if showErr := ops.showNotification(n, func(shown bool) {
			if !shown && onErr != nil {
				onErr(errors.New("notification was not shown (system refused or notification service unavailable)"))
			}
		}); showErr != nil && onErr != nil {
			onErr(showErr)
		}
	})
	if !posted && onErr != nil {
		onErr(errors.New("host scope disposed"))
	}
}

const defaultNotificationSound = "message-new-instant"

func sanitizeSoundName(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > 64 {
		return platformDefaultSound()
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return platformDefaultSound()
		}
	}
	return name
}

func platformDefaultSound() string {
	if host.CurrentPlatform() == "linux" {
		return defaultNotificationSound
	}
	return ""
}

func (h *ScopeHost) NotificationPermission() (string, error) {
	ops, err := h.getOps()
	if err != nil {
		return "unknown", err
	}
	ch := make(chan string, 1)
	posted := ops.post(func() {
		ops.notificationPermission(func(p core.NotificationPermission) {
			ch <- mapNotificationPermission(p)
		})
	})
	if !posted {
		return "unknown", errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		h.setCachedPerm("notifications", st)
		return st, nil
	case <-time.After(h.timeout):
		return "unknown", errors.New("notificationPermission timed out")
	}
}

func (h *ScopeHost) RequestNotificationPermission() (string, error) {
	ops, err := h.getOps()
	if err != nil {
		return "unknown", err
	}
	ch := make(chan string, 1)
	posted := ops.post(func() {
		ops.requestNotificationPermission(func(p core.NotificationPermission) {
			ch <- mapNotificationPermission(p)
		})
	})
	if !posted {
		return "unknown", errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		h.setCachedPerm("notifications", st)
		return st, nil
	case <-time.After(hostPermissionWait):
		return "unknown", errors.New("requestNotificationPermission timed out")
	}
}

func (h *ScopeHost) PermissionStatus(name string) (string, error) {
	if name == "notifications" {
		return h.NotificationPermission()
	}
	if name == "overlay" {
		res, err := h.OverlayPermission()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("overlay", res.Status)
		return res.Status, nil
	}
	if name == "usageStats" {
		res, err := h.VideoWatchStatus()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("usageStats", res.Permission)
		return res.Permission, nil
	}
	perm, ok := mapPermissionName(name)
	if !ok {
		return "unknown", fmt.Errorf("unknown permission: %s", name)
	}
	ops, err := h.getOps()
	if err != nil {
		return "unknown", err
	}
	ch := make(chan string, 1)
	posted := ops.post(func() {
		ops.permissionStatus(perm, func(s core.PermissionStatus) {
			ch <- mapPermissionStatus(s)
		})
	})
	if !posted {
		return "unknown", errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		h.setCachedPerm(name, st)
		return st, nil
	case <-time.After(h.timeout):
		return "unknown", errors.New("permissionStatus timed out")
	}
}

func (h *ScopeHost) RequestPermission(name string) (string, error) {
	if name == "notifications" {
		return h.RequestNotificationPermission()
	}
	if name == "overlay" {
		res, err := h.RequestOverlayPermission()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("overlay", res.Status)
		return res.Status, nil
	}
	if name == "usageStats" {
		_, _ = h.OpenUsageStatsSettings()
		res, err := h.VideoWatchStatus()
		if err != nil {
			return "unknown", err
		}
		h.setCachedPerm("usageStats", res.Permission)
		return res.Permission, nil
	}
	perm, ok := mapPermissionName(name)
	if !ok {
		return "unknown", fmt.Errorf("unknown permission: %s", name)
	}
	ops, err := h.getOps()
	if err != nil {
		return "unknown", err
	}
	ch := make(chan string, 1)
	posted := ops.post(func() {
		ops.requestPermission(perm, func(s core.PermissionStatus) {
			ch <- mapPermissionStatus(s)
		})
	})
	if !posted {
		return "unknown", errors.New("host scope disposed")
	}
	select {
	case st := <-ch:
		h.setCachedPerm(name, st)
		return st, nil
	case <-time.After(hostPermissionWait):
		return "unknown", errors.New("requestPermission timed out")
	}
}

func (h *ScopeHost) OpenPermissionSettings(name string) (bool, error) {
	if name == "overlay" {
		return h.OpenOverlaySettings(false)
	}
	if name == "usageStats" {
		return h.OpenUsageStatsSettings()
	}
	perm, ok := mapPermissionName(name)
	if !ok {
		return false, fmt.Errorf("unknown permission: %s", name)
	}
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	ch := make(chan bool, 1)
	posted := ops.post(func() {
		ops.openPermissionSettings(perm, func(opened bool) {
			ch <- opened
		})
	})
	if !posted {
		return false, errors.New("host scope disposed")
	}
	select {
	case opened := <-ch:
		return opened, nil
	case <-time.After(h.timeout):
		return false, errors.New("openPermissionSettings timed out")
	}
}

func (h *ScopeHost) OpenURL(u string) (bool, error) {
	if !host.AllowedURL(u) {
		return false, fmt.Errorf("URL scheme not allowed")
	}
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	ch := make(chan bool, 1)
	posted := ops.post(func() {
		ops.openURL(u, func(opened bool) {
			ch <- opened
		})
	})
	if !posted {
		return false, errors.New("host scope disposed")
	}
	select {
	case opened := <-ch:
		return opened, nil
	case <-time.After(h.timeout):
		return false, errors.New("openURL timed out")
	}
}

func (h *ScopeHost) ClipboardRead() (string, error) {
	ops, err := h.getOps()
	if err != nil {
		return "", err
	}
	ch := make(chan string, 1)
	posted := ops.post(func() {
		ops.readClipboard(func(text string) {
			ch <- text
		})
	})
	if !posted {
		return "", errors.New("host scope disposed")
	}
	select {
	case text := <-ch:
		return text, nil
	case <-time.After(h.timeout):
		return "", errors.New("clipboard read timed out")
	}
}

func (h *ScopeHost) ClipboardWrite(text string) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	ch := make(chan error, 1)
	posted := ops.post(func() {
		if ops.setClipboard == nil {
			ch <- errors.New("clipboard write unavailable")
			return
		}
		ch <- ops.setClipboard(text)
	})
	if !posted {
		return errors.New("host scope disposed")
	}
	select {
	case err := <-ch:
		return err
	case <-time.After(h.timeout):
		return errors.New("clipboard write timed out")
	}
}

func (h *ScopeHost) KeepAwake(on bool) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	done := make(chan struct{}, 1)
	posted := ops.post(func() {
		h.mu.Lock()
		prev := h.release
		h.release = nil
		h.mu.Unlock()
		if prev != nil {
			prev()
		}
		if on && ops.keepAwake != nil {
			rel := ops.keepAwake("amadeus:keepawake", core.KeepAwakeOptions{Display: true})
			h.mu.Lock()
			h.release = rel
			h.mu.Unlock()
		}
		done <- struct{}{}
	})
	if !posted {
		return errors.New("host scope disposed")
	}
	select {
	case <-done:
		return nil
	case <-time.After(h.timeout):
		return errors.New("keepAwake timed out")
	}
}

// --- DeviceBackend ---

func (h *ScopeHost) DeviceStatus() (host.DeviceStatus, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.DeviceStatus{}, err
	}
	if ops.deviceStatus == nil {
		return host.DeviceStatus{Platform: host.CurrentPlatform(), Connected: true, Network: "unknown", Foreground: true}, nil
	}
	type statusResult struct {
		st     host.DeviceStatus
		idleCh <-chan float64
	}
	ch := make(chan statusResult, 1)
	if !ops.post(func() {
		st, idleCh := ops.deviceStatus()
		ch <- statusResult{st: st, idleCh: idleCh}
	}) {
		return host.DeviceStatus{}, errors.New("host scope disposed")
	}
	select {
	case res := <-ch:
		st := res.st
		// 2-2: wait for the async idle sample on this goroutine (never the
		// engine's, so the engine keeps pumping the event that delivers it).
		if st.Screen != nil && res.idleCh != nil {
			if secs, ok := waitIdle(res.idleCh, idleSampleWait); ok {
				st.Screen.IdleSeconds = &secs
			}
		}
		return st, nil
	case <-time.After(h.timeout):
		return host.DeviceStatus{}, errors.New("deviceStatus timed out")
	}
}

func (h *ScopeHost) SetStatusBar(mode string, immersive *bool) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.setStatusBar == nil {
		return nil
	}
	done := make(chan struct{}, 1)
	if !ops.post(func() {
		ops.setStatusBar(mode, immersive)
		done <- struct{}{}
	}) {
		return errors.New("host scope disposed")
	}
	select {
	case <-done:
		return nil
	case <-time.After(h.timeout):
		return errors.New("setStatusBar timed out")
	}
}

func (h *ScopeHost) PlayHaptic(style string) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.playHaptic == nil {
		return nil
	}
	done := make(chan struct{}, 1)
	if !ops.post(func() {
		ops.playHaptic(style)
		done <- struct{}{}
	}) {
		return errors.New("host scope disposed")
	}
	select {
	case <-done:
		return nil
	case <-time.After(h.timeout):
		return errors.New("playHaptic timed out")
	}
}

func (h *ScopeHost) HideKeyboard() error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.dismissKeyboard == nil {
		return nil
	}
	done := make(chan struct{}, 1)
	if !ops.post(func() {
		ops.dismissKeyboard()
		done <- struct{}{}
	}) {
		return errors.New("host scope disposed")
	}
	select {
	case <-done:
		return nil
	case <-time.After(h.timeout):
		return errors.New("hideKeyboard timed out")
	}
}

func (h *ScopeHost) ExitApp() error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.exitApp == nil {
		return nil
	}
	done := make(chan struct{}, 1)
	if !ops.post(func() {
		ops.exitApp()
		done <- struct{}{}
	}) {
		return errors.New("host scope disposed")
	}
	select {
	case <-done:
		return nil
	case <-time.After(h.timeout):
		return errors.New("exitApp timed out")
	}
}

func (h *ScopeHost) Locate() (host.LocationResult, error) {
	ops, err := h.getOps()
	if err != nil {
		return host.LocationResult{}, err
	}
	if ops.locate == nil {
		return host.LocationResult{}, errors.New("location unavailable")
	}
	// Request location permission first if not yet granted.
	if st, pErr := h.PermissionStatus("location"); pErr == nil && st == "not-asked" {
		_, _ = h.RequestPermission("location")
	}
	type res struct {
		fix core.LocationFix
		err error
	}
	ch := make(chan res, 1)
	if !ops.post(func() {
		ops.locate(func(fix core.LocationFix, err error) {
			ch <- res{fix: fix, err: err}
		})
	}) {
		return host.LocationResult{}, errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return host.LocationResult{}, r.err
		}
		acc := 0.0
		if r.fix.HorizontalAccuracy.Valid {
			acc = r.fix.HorizontalAccuracy.Value
		}
		return host.LocationResult{
			Latitude:  r.fix.Latitude,
			Longitude: r.fix.Longitude,
			Accuracy:  acc,
		}, nil
	case <-time.After(locationCallTimeout):
		return host.LocationResult{}, errors.New("location timed out")
	}
}

// --- MediaPickerBackend ---

func (h *ScopeHost) PickImages(req host.PickImagesRequest) ([]host.PickedFileInfo, error) {
	ops, err := h.getOps()
	if err != nil {
		return nil, err
	}
	if ops.pickImages == nil {
		return nil, errors.New("image picker unavailable")
	}
	linuxPortalFallback := hostPickTargetOS() == "linux"
	if linuxPortalFallback && ops.pickImagesSilent != nil && ops.pickImagesSilent() {
		return nil, errors.New(noFileChooserMessage)
	}
	store, err := h.getPickedStore()
	if err != nil {
		return nil, err
	}
	ch := make(chan []core.PickedFile, 1)
	if !ops.post(func() {
		ops.pickImages(core.PickOptions{
			Multiple:     req.Multiple,
			Limit:        req.Limit,
			MaxDimension: req.MaxDimension,
			Quality:      req.Quality,
		}, func(files []core.PickedFile) {
			// Clear any prior silence latch as soon as a real picker answers (H7).
			if ops.clearPickSilent != nil {
				ops.clearPickSilent()
			}
			ch <- files
		})
	}) {
		return nil, errors.New("host scope disposed")
	}
	wait := interactiveCallTimeout
	if linuxPortalFallback {
		wait = hostPickAnswerWait
	}
	select {
	case picked := <-ch:
		out := make([]host.PickedFileInfo, 0, len(picked))
		for _, pf := range picked {
			if pf.TooLarge > 0 && len(pf.Data) == 0 {
				return nil, fmt.Errorf("image %q exceeds size limit (%d bytes)", pf.Name, pf.TooLarge)
			}
			if len(pf.Data) == 0 {
				continue
			}
			info, err := store.Register(appserver.PickedEntry{
				Name: pf.Name,
				MIME: pf.MIME,
				Data: pf.Data,
			})
			if err != nil {
				return nil, err
			}
			out = append(out, info)
		}
		return out, nil
	case <-time.After(wait):
		if linuxPortalFallback {
			// Linux desktop without portal/GTK schema: chooser never opens.
			if ops.notePickSilent != nil {
				ops.notePickSilent()
			}
			return nil, errors.New(noFileChooserMessage)
		}
		return nil, errors.New("image picker timed out")
	}
}

func (h *ScopeHost) PickFiles(req host.PickFilesRequest) ([]host.PickedFileInfo, error) {
	ops, err := h.getOps()
	if err != nil {
		return nil, err
	}
	if ops.pickFiles == nil {
		return nil, errors.New("file picker unavailable")
	}
	linuxPortalFallback := hostPickTargetOS() == "linux"
	if linuxPortalFallback && ops.pickImagesSilent != nil && ops.pickImagesSilent() {
		return nil, errors.New(noFileChooserMessage)
	}
	store, err := h.getPickedStore()
	if err != nil {
		return nil, err
	}
	type res struct {
		files []core.File
		err   error
	}
	ch := make(chan res, 1)
	if !ops.post(func() {
		ops.pickFiles(core.PickFilesOptions{
			Multiple: req.Multiple,
			Limit:    req.Limit,
			Types:    req.Types,
			Title:    req.Title,
		}, func(files []core.File, err error) {
			if ops.clearPickSilent != nil {
				ops.clearPickSilent()
			}
			ch <- res{files: files, err: err}
		})
	}) {
		return nil, errors.New("host scope disposed")
	}
	wait := interactiveCallTimeout
	if linuxPortalFallback {
		wait = hostPickAnswerWait
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		out := make([]host.PickedFileInfo, 0, len(r.files))
		for _, f := range r.files {
			entry := appserver.PickedEntry{
				Name:      f.Name,
				MIME:      f.MIME,
				Path:      f.Path,
				Temporary: f.Temporary,
				Size:      f.Size,
			}
			if entry.Path == "" && f.Opener != nil {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				data, err := io.ReadAll(io.LimitReader(rc, 64<<20))
				_ = rc.Close()
				if err != nil {
					return nil, err
				}
				entry.Data = data
			}
			info, err := store.Register(entry)
			if err != nil {
				return nil, err
			}
			out = append(out, info)
		}
		return out, nil
	case <-time.After(wait):
		if linuxPortalFallback {
			if ops.notePickSilent != nil {
				ops.notePickSilent()
			}
			return nil, errors.New(noFileChooserMessage)
		}
		return nil, errors.New("file picker timed out")
	}
}

func (h *ScopeHost) TakePhoto(req host.TakePhotoRequest) (*host.PickedFileInfo, error) {
	ops, err := h.getOps()
	if err != nil {
		return nil, err
	}
	if ops.takePhoto == nil {
		return nil, errors.New("camera capture unavailable")
	}
	store, err := h.getPickedStore()
	if err != nil {
		return nil, err
	}
	type res struct {
		photo *core.PickedFile
		err   error
	}
	ch := make(chan res, 1)
	if !ops.post(func() {
		ops.takePhoto(core.PhotoOptions{
			MaxDimension: req.MaxDimension,
			Quality:      req.Quality,
		}, func(photo *core.PickedFile, err error) {
			ch <- res{photo: photo, err: err}
		})
	}) {
		return nil, errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		if r.photo == nil || len(r.photo.Data) == 0 {
			return nil, nil
		}
		info, err := store.Register(appserver.PickedEntry{
			Name: r.photo.Name,
			MIME: r.photo.MIME,
			Data: r.photo.Data,
		})
		if err != nil {
			return nil, err
		}
		return &info, nil
	case <-time.After(interactiveCallTimeout):
		return nil, errors.New("takePhoto timed out")
	}
}

// --- AppUpdateBackend ---

func (h *ScopeHost) CanInstallPackages() (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	if ops.canInstallPackages == nil {
		return false, nil
	}
	ch := make(chan bool, 1)
	if !ops.post(func() {
		ops.canInstallPackages(func(allowed bool) { ch <- allowed })
	}) {
		return false, errors.New("host scope disposed")
	}
	select {
	case ok := <-ch:
		return ok, nil
	case <-time.After(h.timeout):
		return false, errors.New("canInstallPackages timed out")
	}
}

func (h *ScopeHost) OpenInstallSettings() (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	if ops.openInstallSettings == nil {
		return false, nil
	}
	ch := make(chan bool, 1)
	if !ops.post(func() {
		ops.openInstallSettings(func(opened bool) { ch <- opened })
	}) {
		return false, errors.New("host scope disposed")
	}
	select {
	case ok := <-ch:
		return ok, nil
	case <-time.After(h.timeout):
		return false, errors.New("openInstallSettings timed out")
	}
}

func (h *ScopeHost) DownloadAndInstallAPK(downloadURL, md5Hex string, onProgress func(host.AppUpdateProgress)) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.installPackage == nil {
		return errors.New("APK installation is only supported on Android")
	}
	cacheRoot := os.TempDir()
	if ops.cacheDir != nil {
		chDir := make(chan string, 1)
		if ops.post(func() { chDir <- ops.cacheDir() }) {
			select {
			case d := <-chDir:
				if strings.TrimSpace(d) != "" {
					cacheRoot = d
				}
			case <-time.After(h.timeout):
			}
		}
	}
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return err
	}
	apkPath := filepath.Join(cacheRoot, "amadeus-update.apk")

	ctx, cancel := context.WithTimeout(context.Background(), interactiveCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download APK failed: HTTP %d", resp.StatusCode)
	}

	tmpPath := apkPath + ".part"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	hasher := md5.New()
	total := resp.ContentLength
	var written int64
	lastPct := -1
	buf := make([]byte, 32*1024)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				_ = f.Close()
				_ = os.Remove(tmpPath)
				return wErr
			}
			_, _ = hasher.Write(buf[:n])
			written += int64(n)
			if onProgress != nil {
				pct := 0
				if total > 0 {
					pct = int((written * 100) / total)
					if pct > 100 {
						pct = 100
					}
				}
				if pct != lastPct {
					lastPct = pct
					onProgress(host.AppUpdateProgress{Percent: pct, Bytes: written, Total: total})
				}
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return rErr
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if want := strings.ToLower(strings.TrimSpace(md5Hex)); want != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != want {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("APK MD5 mismatch: got %s want %s", got, want)
		}
	}
	if err := os.Rename(tmpPath, apkPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	type installRes struct {
		started bool
		err     error
	}
	ch := make(chan installRes, 1)
	if !ops.post(func() {
		ops.installPackage(apkPath, func(started bool, iErr error) {
			ch <- installRes{started: started, err: iErr}
		})
	}) {
		return errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if !r.started {
			return errors.New("system package installer did not start")
		}
		return nil
	case <-time.After(h.timeout):
		return errors.New("installPackage timed out")
	}
}

// --- AndroidHostBackend (delegates to internal/platform.NativeBridge) ---

func (h *ScopeHost) HasAndroidHost() bool {
	nb := h.getNativeBridge()
	return nb != nil && nb.HasEmbeddedHost()
}

func (h *ScopeHost) callAndroidHost(method string, payload any, dst any) error {
	nb := h.getNativeBridge()
	if nb == nil {
		return errors.New("android host bridge unavailable")
	}
	type res struct {
		raw []byte
		err error
	}
	ch := make(chan res, 1)
	nb.CallHostJSON(method, payload, func(raw []byte, err error) {
		ch <- res{raw: raw, err: err}
	})
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if dst != nil && len(r.raw) > 0 {
			return json.Unmarshal(r.raw, dst)
		}
		return nil
	case <-time.After(h.timeout):
		return fmt.Errorf("%s timed out", method)
	}
}

func (h *ScopeHost) AlarmSync(alarms []host.AlarmRecord) (host.AlarmCapabilities, error) {
	var out host.AlarmCapabilities
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("alarm.sync", map[string]any{"alarms": alarms}, &out)
	return out, err
}

func (h *ScopeHost) AlarmCapabilities() (host.AlarmCapabilities, error) {
	var out host.AlarmCapabilities
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("alarm.capabilities", nil, &out)
	return out, err
}

func (h *ScopeHost) OpenExactAlarmSettings() error {
	if !h.HasAndroidHost() {
		return nil
	}
	return h.callAndroidHost("alarm.openExactSettings", nil, nil)
}

func (h *ScopeHost) OpenFullScreenIntentSettings() error {
	if !h.HasAndroidHost() {
		return nil
	}
	return h.callAndroidHost("alarm.openFullScreenSettings", nil, nil)
}

func (h *ScopeHost) ConsumePendingCall() (*host.IncomingCallPayload, error) {
	nb := h.getNativeBridge()
	if nb == nil {
		return &host.IncomingCallPayload{Pending: false}, nil
	}
	if pending := nb.ConsumePendingCall(); pending != nil {
		return &host.IncomingCallPayload{
			Pending:  true,
			Message:  pending.Message,
			Source:   pending.Source,
			AlarmID:  pending.AlarmID,
			Answered: pending.Answered,
		}, nil
	}
	return &host.IncomingCallPayload{Pending: false}, nil
}

func (h *ScopeHost) AudioBgStartBackground() (host.AudioBgStatus, error) {
	var out host.AudioBgStatus
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("audioBg.startBackground", nil, &out)
	return out, err
}

func (h *ScopeHost) AudioBgStopBackground() (host.AudioBgStatus, error) {
	var out host.AudioBgStatus
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("audioBg.stopBackground", nil, &out)
	return out, err
}

func (h *ScopeHost) AudioBgActivateCapture() (host.AudioBgStatus, error) {
	var out host.AudioBgStatus
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("audioBg.activateCapture", nil, &out)
	return out, err
}

func (h *ScopeHost) AudioBgDeactivateCapture() (host.AudioBgStatus, error) {
	var out host.AudioBgStatus
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("audioBg.deactivateCapture", nil, &out)
	return out, err
}

func (h *ScopeHost) AudioBgGetStatus() (host.AudioBgStatus, error) {
	var out host.AudioBgStatus
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("audioBg.getStatus", nil, &out)
	return out, err
}

func (h *ScopeHost) AudioBgWasServiceKilled() (bool, error) {
	if !h.HasAndroidHost() {
		return false, nil
	}
	var out struct {
		Killed bool `json:"killed"`
	}
	err := h.callAndroidHost("audioBg.wasServiceKilled", nil, &out)
	return out.Killed, err
}

func (h *ScopeHost) AudioBgIsBatteryOptimizationExempt() (bool, error) {
	if !h.HasAndroidHost() {
		return false, nil
	}
	var out struct {
		Exempt bool `json:"exempt"`
	}
	err := h.callAndroidHost("audioBg.isBatteryOptimizationExempt", nil, &out)
	return out.Exempt, err
}

func (h *ScopeHost) AudioBgRequestBatteryOptimizationExemption() (host.AudioBgStatus, error) {
	var out host.AudioBgStatus
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("audioBg.requestBatteryExemption", nil, &out)
	return out, err
}

func (h *ScopeHost) AudioBgGetOemProfile() (host.OemProfile, error) {
	fallback := host.OemProfile{Vendor: "other"}
	if !h.HasAndroidHost() {
		return fallback, nil
	}
	var out host.OemProfile
	if err := h.callAndroidHost("audioBg.getOemProfile", nil, &out); err != nil {
		return fallback, nil
	}
	if out.Vendor == "" {
		out.Vendor = "other"
	}
	return out, nil
}

func (h *ScopeHost) AudioBgOpenManufacturerBatterySettings() error {
	if !h.HasAndroidHost() {
		return nil
	}
	return h.callAndroidHost("audioBg.openManufacturerBattery", nil, nil)
}

func (h *ScopeHost) AudioBgOpenBackgroundPopupSettings() error {
	if !h.HasAndroidHost() {
		return nil
	}
	return h.callAndroidHost("audioBg.openPopupSettings", nil, nil)
}

// --- OverlayBackend ---

func (h *ScopeHost) OverlayPermission() (host.OverlayPermissionResult, error) {
	ops, err := h.getOps()
	if err == nil && ops.overlayPermission != nil {
		ch := make(chan core.OverlayPermission, 1)
		if ops.post(func() {
			ops.overlayPermission(func(p core.OverlayPermission) { ch <- p })
		}) {
			select {
			case p := <-ch:
				st := mapOverlayPermissionString(p)
				h.setCachedPerm("overlay", st)
				return host.OverlayPermissionResult{
					Status:    st,
					Supported: p != core.OverlayUnavailable,
				}, nil
			case <-time.After(h.timeout):
			}
		}
	}
	if h.HasAndroidHost() {
		var out struct {
			Status    string `json:"status"`
			Supported bool   `json:"supported"`
		}
		if err := h.callAndroidHost("overlay.permission", nil, &out); err == nil && out.Status != "" {
			h.setCachedPerm("overlay", out.Status)
			return host.OverlayPermissionResult{Status: out.Status, Supported: out.Supported}, nil
		}
	}
	return host.OverlayPermissionResult{Status: "unavailable", Supported: false}, nil
}

func (h *ScopeHost) RequestOverlayPermission() (host.OverlayPermissionResult, error) {
	if h.HasAndroidHost() {
		cur, _ := h.OverlayPermission()
		if cur.Status == "granted" {
			return host.OverlayPermissionResult{Status: "granted", Supported: true, Opened: false}, nil
		}
		// L3: Prefer system ACTION_MANAGE_OVERLAY_PERMISSION by default so
		// Settings.canDrawOverlays matches the toggled page directly.
		opened, err := h.OpenOverlaySettings(true)
		if err == nil && opened {
			after, _ := h.OverlayPermission()
			return host.OverlayPermissionResult{
				Status:    after.Status,
				Supported: true,
				Opened:    true,
			}, nil
		}
	}
	ops, err := h.getOps()
	if err != nil {
		return host.OverlayPermissionResult{Status: "unavailable", Supported: false}, err
	}
	if ops.requestOverlayPermission == nil {
		return host.OverlayPermissionResult{Status: "unavailable", Supported: false}, nil
	}
	ch := make(chan core.OverlayPermission, 1)
	if !ops.post(func() {
		ops.requestOverlayPermission(func(p core.OverlayPermission) { ch <- p })
	}) {
		return host.OverlayPermissionResult{Status: "unavailable", Supported: false}, errors.New("host scope disposed")
	}
	select {
	case p := <-ch:
		st := mapOverlayPermissionString(p)
		h.setCachedPerm("overlay", st)
		return host.OverlayPermissionResult{
			Status:    st,
			Supported: p != core.OverlayUnavailable,
			Opened:    p != core.OverlayUnavailable,
		}, nil
	case <-time.After(interactiveCallTimeout):
		return host.OverlayPermissionResult{Status: "denied", Supported: true, Opened: true}, nil
	}
}

func (h *ScopeHost) OpenOverlaySettings(preferSystem bool) (bool, error) {
	if h.HasAndroidHost() {
		var out struct {
			Opened bool `json:"opened"`
		}
		if err := h.callAndroidHost("overlay.openSettings", map[string]any{"preferSystem": preferSystem}, &out); err == nil {
			return out.Opened, nil
		}
	}
	res, err := h.RequestOverlayPermission()
	if err != nil {
		return false, err
	}
	return res.Opened || res.Status == "granted", nil
}

// --- WidgetBackend ---

func (h *ScopeHost) CanPinAndroidWidget(kind string) bool {
	if !h.HasAndroidHost() {
		return false
	}
	if strings.TrimSpace(kind) == "" {
		kind = amadeusWidgetKind
	}
	h.mu.RLock()
	if h.canPinKind == kind && !h.canPinCheckedAt.IsZero() && time.Since(h.canPinCheckedAt) < 60*time.Second {
		val := h.canPinCached
		h.mu.RUnlock()
		return val
	}
	h.mu.RUnlock()
	var out struct {
		Supported bool `json:"supported"`
	}
	if err := h.callAndroidHost("widget.canPin", map[string]any{"kind": kind}, &out); err != nil {
		return false
	}
	h.mu.Lock()
	h.canPinKind = kind
	h.canPinCheckedAt = time.Now()
	h.canPinCached = out.Supported
	h.mu.Unlock()
	return out.Supported
}

// SetOnHostCacheUpdated registers a callback fired when background Android host
// capability probes (widget.canPin / pip.status) populate or change cached values.
func (h *ScopeHost) SetOnHostCacheUpdated(fn func()) {
	h.mu.Lock()
	h.onHostCacheUpdated = fn
	h.mu.Unlock()
}

func (h *ScopeHost) notifyHostCacheUpdated() {
	h.mu.RLock()
	fn := h.onHostCacheUpdated
	h.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// WarmAndroidHostCaches asynchronously primes widget.canPin and pip.status caches
// once the embedded Android host becomes ready so first-frame capability snapshots
// converge quickly without blocking the engine goroutine.
func (h *ScopeHost) WarmAndroidHostCaches() {
	if h == nil || !h.HasAndroidHost() {
		return
	}
	h.refreshCanPinAsync(amadeusWidgetKind)
	h.refreshPipStatusAsync()
}

func (h *ScopeHost) refreshCanPinAsync(kind string) {
	if !h.canPinRefreshing.CompareAndSwap(false, true) {
		return
	}
	go func(k string) {
		defer h.canPinRefreshing.Store(false)
		h.mu.RLock()
		prevKnown := h.canPinKind == k && !h.canPinCheckedAt.IsZero()
		prevVal := h.canPinCached
		h.mu.RUnlock()

		var out struct {
			Supported bool `json:"supported"`
		}
		if err := h.callAndroidHost("widget.canPin", map[string]any{"kind": k}, &out); err != nil {
			return
		}
		h.mu.Lock()
		h.canPinKind = k
		h.canPinCheckedAt = time.Now()
		h.canPinCached = out.Supported
		h.mu.Unlock()
		if !prevKnown || prevVal != out.Supported {
			h.notifyHostCacheUpdated()
		}
	}(kind)
}

func (h *ScopeHost) refreshPipStatusAsync() {
	if !h.pipRefreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer h.pipRefreshing.Store(false)
		h.mu.RLock()
		prevCached := h.pipCached
		prev := h.pipCache
		h.mu.RUnlock()
		st, err := h.PipStatus()
		if err != nil {
			return
		}
		if !prevCached || prev != st {
			h.notifyHostCacheUpdated()
		}
	}()
}

// CachedCanPinAndroidWidgetState returns (canPin, known) without issuing a
// synchronous cross-process IPC. On first cache miss it returns (false, false)
// so callers can surface "unknown" instead of a misleading false, while kicking
// off a single-flight background refresh that notifies listeners on completion.
func (h *ScopeHost) CachedCanPinAndroidWidgetState(kind string) (canPin bool, known bool) {
	if !h.HasAndroidHost() {
		return false, true
	}
	if strings.TrimSpace(kind) == "" {
		kind = amadeusWidgetKind
	}
	h.mu.RLock()
	fresh := h.canPinKind == kind && !h.canPinCheckedAt.IsZero()
	val := h.canPinCached
	stale := fresh && time.Since(h.canPinCheckedAt) >= 60*time.Second
	h.mu.RUnlock()
	if !fresh || stale {
		h.refreshCanPinAsync(kind)
	}
	return val, fresh
}

// CachedCanPinAndroidWidget returns the cached widget-pin capability without
// issuing a synchronous cross-process IPC; primes the cache asynchronously on miss.
func (h *ScopeHost) CachedCanPinAndroidWidget(kind string) bool {
	val, _ := h.CachedCanPinAndroidWidgetState(kind)
	return val
}

func (h *ScopeHost) PinAndroidWidget(kind string) (host.WidgetPinResult, error) {
	if strings.TrimSpace(kind) == "" {
		kind = amadeusWidgetKind
	}
	if !h.HasAndroidHost() {
		return host.WidgetPinResult{
			Supported: false,
			Requested: false,
			Kind:      kind,
			Reason:    "当前环境不支持一键添加桌面小组件，请在手机桌面长按空白处手动添加 Amadeus 小组件",
		}, nil
	}
	var out host.WidgetPinResult
	if err := h.callAndroidHost("widget.pin", map[string]any{"kind": kind}, &out); err != nil {
		return host.WidgetPinResult{Supported: false, Requested: false, Kind: kind, Reason: err.Error()}, nil
	}
	if out.Kind == "" {
		out.Kind = kind
	}
	return out, nil
}

func (h *ScopeHost) WidgetStatus() (host.WidgetStatusResult, error) {
	h.mu.RLock()
	ctrl := h.widgetCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.WidgetStatusResult{
			Available: false,
			CanPin:    h.CanPinAndroidWidget(amadeusWidgetKind),
			Kind:      amadeusWidgetKind,
		}, nil
	}
	return ctrl.Status(), nil
}

func (h *ScopeHost) RefreshWidget() (host.WidgetRefreshResult, error) {
	h.mu.RLock()
	ctrl := h.widgetCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.WidgetRefreshResult{
			OK:      true,
			Updated: false,
			Kind:    amadeusWidgetKind,
			Reason:  "当前平台不支持桌面小组件",
		}, nil
	}
	return ctrl.RefreshNow(), nil
}

func (h *ScopeHost) PinWidget(kind string) (host.WidgetPinResult, error) {
	h.mu.RLock()
	ctrl := h.widgetCtrl
	h.mu.RUnlock()
	if ctrl != nil {
		return ctrl.Pin(kind)
	}
	return h.PinAndroidWidget(kind)
}

// --- PipBackend ---

func (h *ScopeHost) PipStatus() (host.PipStatusResult, error) {
	if !h.HasAndroidHost() {
		return host.PipStatusResult{OK: true, Supported: false}, nil
	}
	var out host.PipStatusResult
	if err := h.callAndroidHost("pip.status", nil, &out); err != nil {
		return host.PipStatusResult{OK: false, Supported: false}, err
	}
	out.OK = true
	h.mu.Lock()
	h.pipCache = out
	h.pipCached = true
	h.mu.Unlock()
	return out, nil
}

// CachedPipStatus returns the last known PiP status without synchronous IPC,
// triggering a single-flight background refresh on first miss.
// Never synthesizes an optimistic Supported=true/Enabled=true on an unprimed first
// frame: returns (hint, false) so Capabilities() marks PipCap.Status="unknown"
// until the real host response arrives (or uses ping's pipSupported=false when known).
func (h *ScopeHost) CachedPipStatus() (host.PipStatusResult, bool) {
	if !h.HasAndroidHost() {
		return host.PipStatusResult{}, false
	}
	h.mu.RLock()
	ok := h.pipCached
	st := h.pipCache
	nb := h.nativeBridge
	h.mu.RUnlock()
	if ok {
		return st, true
	}
	h.refreshPipStatusAsync()
	if nb != nil {
		if pingSupported, pingKnown := nb.HostPipSupported(); pingKnown {
			if !pingSupported {
				return host.PipStatusResult{OK: true, Supported: false, Enabled: false}, true
			}
			return host.PipStatusResult{OK: false, Supported: true, Enabled: false}, false
		}
	}
	return host.PipStatusResult{OK: false, Supported: false, Enabled: false}, false
}

func (h *ScopeHost) UpdateCachedPipActive(active bool) {
	h.mu.Lock()
	if h.pipCached {
		h.pipCache.Active = active
	}
	h.mu.Unlock()
}

func (h *ScopeHost) SetPipState(req host.PipStateRequest) (host.PipStatusResult, error) {
	if !h.HasAndroidHost() {
		return host.PipStatusResult{OK: true, Supported: false}, nil
	}
	payload := map[string]any{"enter": req.Enter}
	if req.InCall != nil {
		payload["inCall"] = *req.InCall
	}
	if req.Enabled != nil {
		payload["enabled"] = *req.Enabled
	}
	var out host.PipStatusResult
	if err := h.callAndroidHost("pip.setState", payload, &out); err != nil {
		return host.PipStatusResult{OK: false, Supported: false}, err
	}
	out.OK = true
	h.mu.Lock()
	h.pipCache = out
	h.pipCached = true
	h.mu.Unlock()
	return out, nil
}

func (h *ScopeHost) LastVideoWatchAlert() string {
	h.mu.RLock()
	ctrl := h.videoWatchCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return ""
	}
	return ctrl.LastAlertText()
}

// --- VideoWatchBackend (L0 UsageStats) ---

func (h *ScopeHost) VideoWatchStatus() (host.VideoWatchStatusResult, error) {
	h.mu.RLock()
	ctrl := h.videoWatchCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.VideoWatchStatusResult{
			Supported:      false,
			Permission:     "unavailable",
			BlacklistCount: len(sensitiveAppBlacklist),
			Reason:         "仅 Android 端支持屏幕使用时长感知（UsageStats）",
		}, nil
	}
	return ctrl.Status(), nil
}

func (h *ScopeHost) OpenUsageStatsSettings() (bool, error) {
	h.mu.RLock()
	ctrl := h.videoWatchCtrl
	h.mu.RUnlock()
	if ctrl != nil {
		return ctrl.OpenUsageSettings()
	}
	if h.HasAndroidHost() {
		var out struct {
			Opened bool `json:"opened"`
		}
		if err := h.callAndroidHost("usageStats.openSettings", nil, &out); err == nil {
			return out.Opened, nil
		}
	}
	return false, nil
}

func (h *ScopeHost) SensitiveBlacklist() (host.SensitiveBlacklistResult, error) {
	return sensitiveBlacklistSnapshot(), nil
}

// --- MobileScreenBackend (L1 MediaProjection Commentary) ---

func (h *ScopeHost) MobileScreenStatus() (host.MobileScreenStatusResult, error) {
	h.mu.RLock()
	ctrl := h.mobileScreenCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.MobileScreenStatusResult{
			Supported: false,
			Reason:    "仅 Android 端支持「看看这条」按需单帧截屏点评",
		}, nil
	}
	return ctrl.Status(), nil
}

func (h *ScopeHost) TriggerMobileLookOnce(req host.MobileScreenLookRequest) (host.MobileLookLastResult, error) {
	h.mu.RLock()
	ctrl := h.mobileScreenCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.MobileLookLastResult{
			Status:  "error",
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "仅 Android 端支持「看看这条」按需单帧截屏点评",
		}, nil
	}
	return ctrl.TriggerLookOnce(req), nil
}

func (h *ScopeHost) StopMobileScreenSession() (host.MobileScreenStatusResult, error) {
	h.mu.RLock()
	ctrl := h.mobileScreenCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.MobileScreenStatusResult{Supported: false}, nil
	}
	return ctrl.StopSession(), nil
}

func (h *ScopeHost) AckMobileScreenLook(ack host.MobileScreenLookAck) error {
	h.mu.RLock()
	ctrl := h.mobileScreenCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return nil
	}
	return ctrl.AckLook(ack)
}

func (h *ScopeHost) ConsumePendingLookFrame() (host.PendingLookFrame, error) {
	h.mu.RLock()
	ctrl := h.mobileScreenCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.PendingLookFrame{Pending: false}, nil
	}
	return ctrl.ConsumePendingLook(), nil
}

func (h *ScopeHost) SetMobileScreenSessionPrefs(req host.MobileScreenSessionPrefsRequest) (host.MobileScreenStatusResult, error) {
	h.mu.RLock()
	ctrl := h.mobileScreenCtrl
	h.mu.RUnlock()
	if ctrl == nil {
		return host.MobileScreenStatusResult{Supported: false}, nil
	}
	return ctrl.SetSessionPrefs(req), nil
}

func (h *ScopeHost) ScreenCaptureSupported() bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	ops := h.ops
	h.mu.RUnlock()
	if ops != nil && ops.screenCaptureSupported != nil {
		return ops.screenCaptureSupported()
	}
	if runtime.GOOS == "android" && h.HasAndroidHost() {
		return true
	}
	return cachedPlatformScreenCap.Load()
}

func (h *ScopeHost) ScreenCaptureCapability(platformName, screenPerm string) screenCaptureCapability {
	return resolveScreenCaptureCapability(platformName, screenPerm, h.ScreenCaptureSupported())
}

// CaptureScreen performs a one-shot screen capture by posting onto the NSGo
// engine goroutine without blocking it, encoding the first BGRA frame to a
// <=190 KiB JPEG, and awaiting the result with context/timeout cancellation.
func (h *ScopeHost) CaptureScreen(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		t := screenCaptureTimeout
		if runtime.GOOS == "android" && androidScreenCaptureTimeout > t {
			t = androidScreenCaptureTimeout
		}
		var cancelCtx context.CancelFunc
		ctx, cancelCtx = context.WithTimeout(ctx, t)
		defer cancelCtx()
	}
	ops, err := h.getOps()
	if err != nil {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "屏幕捕获不可用（宿主未就绪）",
			Cause:   err,
		}
	}
	if ops.captureScreen == nil {
		capInfo := resolveScreenCaptureCapability(host.CurrentPlatform(), "", false)
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: capInfo.Reason,
		}
	}

	type outcome struct {
		res host.ScreenCaptureResult
		err error
	}
	resCh := make(chan outcome, 1)

	var cancelMu sync.Mutex
	var cancelled bool
	var cancelCapture func()
	abortCapture := func() {
		cancelMu.Lock()
		cancelled = true
		fn := cancelCapture
		cancelCapture = nil
		cancelMu.Unlock()
		if fn != nil {
			fn()
		}
	}

	if !ops.post(func() {
		cancelMu.Lock()
		if cancelled {
			cancelMu.Unlock()
			return
		}
		cancelMu.Unlock()

		stop := ops.captureScreen(req, func(res host.ScreenCaptureResult, err error) {
			select {
			case resCh <- outcome{res: res, err: err}:
			default:
			}
		})

		cancelMu.Lock()
		if cancelled {
			cancelMu.Unlock()
			if stop != nil {
				stop()
			}
			return
		}
		cancelCapture = stop
		cancelMu.Unlock()
	}) {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "屏幕捕获不可用（窗口上下文已释放）",
		}
	}

	select {
	case out := <-resCh:
		return out.res, out.err
	case <-ctx.Done():
		abortCapture()
		return host.ScreenCaptureResult{}, mapScreenCaptureError(ctx.Err())
	}
}

func (h *ScopeHost) Capabilities() host.CapabilitiesSnapshot {
	if h.capsFn != nil {
		return h.capsFn()
	}
	return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: host.CurrentPlatform()}
}

func buildCapabilitiesSnapshot(
	platformName string,
	sc config.SystemCapabilities,
	remindersCount int,
	nextAt string,
	mcpInitialized bool,
	mcpToolCount int,
	mcpLastErr string,
	perms map[string]string,
	trayVisible bool,
) host.CapabilitiesSnapshot {
	if platformName == "" {
		platformName = host.CurrentPlatform()
	}
	pCopy := make(map[string]string, len(allPermissionNames)+2)
	for _, k := range allPermissionNames {
		if v, ok := perms[k]; ok && v != "" {
			pCopy[k] = v
		} else {
			pCopy[k] = "unknown"
		}
	}
	for _, extra := range []string{"overlay", "usageStats"} {
		if v, ok := perms[extra]; ok && v != "" {
			pCopy[extra] = v
		}
	}
	notifPerm := pCopy["notifications"]
	screenPerm := pCopy["screenRecording"]
	inputPerm := pCopy["accessibility"]
	screenSupported := false
	if strings.EqualFold(platformName, host.CurrentPlatform()) {
		screenSupported = cachedPlatformScreenCap.Load()
	}
	screenCapInfo := resolveScreenCaptureCapability(platformName, screenPerm, screenSupported)

	return host.CapabilitiesSnapshot{
		Version:  host.FormatVersion,
		Platform: platformName,
		Capabilities: host.CapabilitiesMap{
			ScreenCapture: host.ScreenCaptureCap{
				Supported:           screenCapInfo.Supported,
				Enabled:             sc.ScreenCapture.Enabled,
				Permission:          screenPerm,
				Modes:               screenCapInfo.Modes,
				FPS:                 sc.ScreenCapture.FPS,
				MaxWidth:            sc.ScreenCapture.MaxWidth,
				JPEGQuality:         sc.ScreenCapture.JPEGQuality,
				AutoIncludeInVision: sc.ScreenCapture.AutoIncludeInVision,
				Mode:                sc.ScreenCapture.Mode,
				Reason:              screenCapInfo.Reason,
			},
			InputControl: host.InputControlCap{
				Supported:           false,
				Enabled:             sc.InputControl.Enabled,
				Permission:          inputPerm,
				Hotkey:              sc.InputControl.Hotkey,
				HotkeyState:         "unsupported",
				Reason:              "P4-2 未交付",
				MaxActionsPerMinute: sc.InputControl.MaxActionsPerMinute,
				Scope:               sc.InputControl.Scope,
				ConfirmDangerous:    sc.InputControl.ConfirmDangerous,
			},
			Reminders: host.RemindersCap{
				Supported:   true,
				Enabled:     sc.Reminders.Enabled,
				Sound:       sc.Reminders.Sound,
				Count:       remindersCount,
				NextAt:      nextAt,
				Permission:  notifPerm,
				TrayVisible: trayVisible,
			},
			Notification: host.NotificationCap{
				Permission: notifPerm,
			},
			MCP: host.MCPCap{
				Enabled:         sc.MCP.Enabled,
				Initialized:     mcpInitialized,
				Tools:           mcpToolCount,
				ServerName:      sc.MCP.ServerName,
				ServerVersion:   sc.MCP.ServerVersion,
				ProtocolVersion: sc.MCP.ProtocolVersion,
				LastError:       mcpLastErr,
			},
			Bridge: host.BridgeCap{
				Version:     host.FormatVersion,
				Ops:         host.SupportedBridgeOps(),
				TrayVisible: trayVisible,
			},
			Fun: &host.FunCap{
				PetBubbles: host.PetBubblesCap{
					Enabled:            sc.Fun.PetBubbles.Enabled,
					QuietHours:         sc.Fun.PetBubbles.QuietHours,
					MaxPerDay:          sc.Fun.PetBubbles.MaxPerDay,
					IntervalMinMinutes: sc.Fun.PetBubbles.IntervalMinMinutes,
					IntervalMaxMinutes: sc.Fun.PetBubbles.IntervalMaxMinutes,
				},
				NotifyVoice: host.NotifyVoiceCap{
					Enabled: sc.Fun.NotifyVoice.Enabled,
				},
				PetGestures: host.PetGesturesCap{
					Enabled: sc.Fun.PetGestures.Enabled,
				},
				CallMe: host.CallMeCap{
					Enabled:     sc.Fun.CallMe.Enabled,
					WakingHours: sc.Fun.CallMe.WakingHours,
					MaxPerDay:   sc.Fun.CallMe.MaxPerDay,
					MinGapHours: sc.Fun.CallMe.MinGapHours,
				},
				ScreenAware: host.ScreenAwareCap{
					Enabled:       sc.Fun.ScreenAware.Enabled,
					LaunchEnabled: screenAwareLaunchEnabled,
				},
				PetTouch: host.PetTouchCap{
					Enabled: sc.Fun.PetTouch.Enabled,
				},
				VideoWatch: &host.VideoWatchCap{
					Enabled:    sc.Fun.VideoWatch.Enabled,
					Supported:  strings.EqualFold(platformName, "android"),
					Thresholds: append([]int(nil), sc.Fun.VideoWatch.Thresholds...),
					Packages:   append([]string(nil), sc.Fun.VideoWatch.Packages...),
				},
			},
		},
		Permissions: pCopy,
	}
}

type screenCaptureMCPAdapter struct {
	scopeHost *ScopeHost
	caps      func() config.SystemCapabilities
}

func (a screenCaptureMCPAdapter) CaptureScreen(ctx context.Context, in mcp.ScreenCaptureParams) (mcp.ScreenCaptureResult, error) {
	sc := config.DefaultSystemCapabilities()
	if a.caps != nil {
		sc = a.caps()
	}
	if !sc.ScreenCapture.Enabled {
		return mcp.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrDisabled,
			Message: "看屏功能未开启，请先在「系统能力」中打开「看屏」开关",
		}
	}
	if a.scopeHost == nil || !a.scopeHost.ScreenCaptureSupported() {
		capInfo := resolveScreenCaptureCapability(host.CurrentPlatform(), "", false)
		return mcp.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: capInfo.Reason,
		}
	}
	maxW := in.MaxWidth
	if maxW <= 0 {
		maxW = sc.ScreenCapture.MaxWidth
	}
	quality := in.JPEGQuality
	if quality <= 0 {
		quality = sc.ScreenCapture.JPEGQuality
	}
	res, err := a.scopeHost.CaptureScreen(ctx, host.ScreenCaptureRequest{
		Display:     in.Display,
		MaxWidth:    maxW,
		JPEGQuality: quality,
	})
	if err != nil {
		return mcp.ScreenCaptureResult{}, err
	}
	return mcp.ScreenCaptureResult{
		ImageBase64: res.ImageBase64,
		MIME:        res.MIME,
		Width:       res.Width,
		Height:      res.Height,
		Bytes:       res.Bytes,
		CapturedAt:  res.CapturedAt,
		Display:     res.Display,
	}, nil
}

type reminderMCPAdapter struct {
	svc *system.ReminderService
}

func (a reminderMCPAdapter) CreateReminder(in mcp.ReminderCreateParams) (mcp.ReminderItem, error) {
	r, err := a.svc.Create(system.CreateInput{
		Title:           in.Title,
		Body:            in.Body,
		At:              in.At,
		Time:            in.Time,
		InMinutes:       in.InMinutes,
		Repeat:          in.Repeat,
		Weekday:         in.Weekday,
		ClientRequestID: in.ClientRequestID,
	})
	if err != nil {
		return mcp.ReminderItem{}, err
	}
	return toMCPReminderItem(r), nil
}

func (a reminderMCPAdapter) ListReminders() []mcp.ReminderItem {
	list := a.svc.List()
	out := make([]mcp.ReminderItem, 0, len(list))
	for _, r := range list {
		out = append(out, toMCPReminderItem(r))
	}
	return out
}

func (a reminderMCPAdapter) DeleteReminder(id string) error {
	return a.svc.Delete(id)
}

func toMCPReminderItem(r system.Reminder) mcp.ReminderItem {
	return mcp.ReminderItem{
		ID:      r.ID,
		Title:   r.Title,
		Body:    r.Body,
		At:      r.At,
		Repeat:  r.Repeat,
		Weekday: r.Weekday,
		Enabled: r.Enabled,
		NextAt:  r.NextAt,
	}
}

type mcpProbeState struct {
	initialized bool
	lastErr     string
}

type shellSystemHost struct {
	provider      config.LocalConfigProvider
	capsHolder    *atomic.Pointer[capabilitiesState]
	reminders     *system.ReminderService
	mcpRegistry   *mcp.Registry
	mcpServer     *mcp.Server
	mcpClient     *mcp.Client
	scopeHost     *ScopeHost
	platform      string
	configInvalid bool
	configProblem string

	petStatusFn    func() *host.PetCap
	widgetStatusFn func() *host.WidgetCap
	videoWatchFn   func() *host.VideoWatchCap
	hotkeysFn      func() []host.HotKeyCap
	screenCapFn    func(platformName, screenPerm string) screenCaptureCapability
	petBubbleState  func() petBubbleRuntimeStatus
	petCallState    func() petCallRuntimeStatus
	onFunChanged    func()
	onFunChangedFns []func()

	mcpState atomic.Pointer[mcpProbeState]

	mu     sync.Mutex
	bridge atomic.Pointer[host.Bridge]
}

func (s *shellSystemHost) MCPState() (initialized bool, lastErr string) {
	if st := s.mcpState.Load(); st != nil {
		return st.initialized, st.lastErr
	}
	return false, ""
}

func (s *shellSystemHost) setMCPState(initialized bool, lastErr string) {
	s.mcpState.Store(&mcpProbeState{initialized: initialized, lastErr: lastErr})
}

var _ appserver.SystemHost = (*shellSystemHost)(nil)

func (s *shellSystemHost) currentCaps() config.SystemCapabilities {
	if p := s.capsHolder.Load(); p != nil {
		return p.caps
	}
	return config.DefaultSystemCapabilities()
}

func (s *shellSystemHost) publishCaps(next config.SystemCapabilities) *capabilitiesState {
	if s.capsHolder == nil {
		return nil
	}
	var prev uint64
	if cur := s.capsHolder.Load(); cur != nil {
		prev = cur.revision
	}
	st := newCapabilitiesState(next, prev)
	s.capsHolder.Store(st)
	return st
}

func (s *shellSystemHost) Capabilities() host.CapabilitiesSnapshot {
	sc := s.currentCaps()
	list := s.reminders.List()
	toolCount := 0
	if sc.MCP.Enabled && s.mcpRegistry != nil {
		toolCount = len(s.mcpRegistry.List())
	}
	var perms map[string]string
	trayVis := false
	if s.scopeHost != nil {
		perms = s.scopeHost.CachedPermissions()
		trayVis = s.scopeHost.TrayVisible()
	}
	mcpInit, mcpErr := s.MCPState()
	snap := buildCapabilitiesSnapshot(
		s.platform,
		sc,
		len(list),
		s.reminders.NextTriggerAt(),
		mcpInit,
		toolCount,
		mcpErr,
		perms,
		trayVis,
	)
	if s.screenCapFn != nil {
		scCap := s.screenCapFn(snap.Platform, snap.Capabilities.ScreenCapture.Permission)
		snap.Capabilities.ScreenCapture.Supported = scCap.Supported
		snap.Capabilities.ScreenCapture.Modes = scCap.Modes
		snap.Capabilities.ScreenCapture.Reason = scCap.Reason
	} else if s.scopeHost != nil {
		scCap := s.scopeHost.ScreenCaptureCapability(snap.Platform, snap.Capabilities.ScreenCapture.Permission)
		snap.Capabilities.ScreenCapture.Supported = scCap.Supported
		snap.Capabilities.ScreenCapture.Modes = scCap.Modes
		snap.Capabilities.ScreenCapture.Reason = scCap.Reason
	}
	if s.petStatusFn != nil {
		snap.Capabilities.Pet = s.petStatusFn()
	}
	if s.widgetStatusFn != nil {
		snap.Capabilities.Widget = s.widgetStatusFn()
	}
	if s.scopeHost != nil && s.scopeHost.HasAndroidHost() {
		if ps, ok := s.scopeHost.CachedPipStatus(); ok {
			snap.Capabilities.Pip = &host.PipCap{
				Supported: ps.Supported,
				Enabled:   ps.Enabled,
				InCall:    ps.InCall,
				Active:    ps.Active,
				Status:    "ready",
			}
		} else {
			snap.Capabilities.Pip = &host.PipCap{
				Supported: ps.Supported,
				Enabled:   false,
				Status:    "unknown",
			}
		}
	}
	if s.hotkeysFn != nil {
		snap.Capabilities.HotKeys = s.hotkeysFn()
	}
	if s.petBubbleState != nil && snap.Capabilities.Fun != nil {
		st := s.petBubbleState()
		snap.Capabilities.Fun.PetBubbles.NextAt = st.NextAt
		snap.Capabilities.Fun.PetBubbles.LastFired = st.LastFired
		snap.Capabilities.Fun.PetBubbles.FiredToday = st.FiredToday
	}
	if s.petCallState != nil && snap.Capabilities.Fun != nil {
		st := s.petCallState()
		snap.Capabilities.Fun.CallMe.NextAt = st.NextAt
		snap.Capabilities.Fun.CallMe.LastFired = st.LastFired
		snap.Capabilities.Fun.CallMe.FiredToday = st.FiredToday
	}
	if s.videoWatchFn != nil && snap.Capabilities.Fun != nil {
		snap.Capabilities.Fun.VideoWatch = s.videoWatchFn()
	}
	return snap
}

// screenCaptureCapOnly builds just the ScreenCaptureCap without triggering
// cross-process IPCs (such as PipStatus/WidgetStatus) while holding s.mu.
func (s *shellSystemHost) screenCaptureCapOnly(cur config.SystemCapabilities) host.ScreenCaptureCap {
	platformName := s.platform
	if platformName == "" {
		platformName = host.CurrentPlatform()
	}
	screenPerm := "unknown"
	if s.scopeHost != nil {
		if p := s.scopeHost.CachedPermissions()["screenRecording"]; p != "" {
			screenPerm = p
		}
	}
	var scCap screenCaptureCapability
	if s.screenCapFn != nil {
		scCap = s.screenCapFn(platformName, screenPerm)
	} else if s.scopeHost != nil {
		scCap = s.scopeHost.ScreenCaptureCapability(platformName, screenPerm)
	} else {
		screenSupported := false
		if strings.EqualFold(platformName, host.CurrentPlatform()) {
			screenSupported = cachedPlatformScreenCap.Load()
		}
		scCap = resolveScreenCaptureCapability(platformName, screenPerm, screenSupported)
	}
	return host.ScreenCaptureCap{
		Supported:           scCap.Supported,
		Enabled:             cur.ScreenCapture.Enabled,
		Permission:          screenPerm,
		Modes:               scCap.Modes,
		FPS:                 cur.ScreenCapture.FPS,
		MaxWidth:            cur.ScreenCapture.MaxWidth,
		JPEGQuality:         cur.ScreenCapture.JPEGQuality,
		AutoIncludeInVision: cur.ScreenCapture.AutoIncludeInVision,
		Mode:                cur.ScreenCapture.Mode,
		Reason:              scCap.Reason,
	}
}

func (s *shellSystemHost) UpdateCapabilities(patch map[string]any) (host.CapabilitiesSnapshot, error) {
	s.mu.Lock()
	if s.configInvalid {
		problem := s.configProblem
		s.mu.Unlock()
		return host.CapabilitiesSnapshot{}, fmt.Errorf("local config is invalid (%s): fix the file and restart the app before changing capabilities", problem)
	}
	cur := s.currentCaps()
	if err := appserver.ValidateScreenCaptureEnable(patch, s.screenCaptureCapOnly(cur)); err != nil {
		s.mu.Unlock()
		return host.CapabilitiesSnapshot{}, err
	}
	next, err := appserver.ApplyCapabilitiesPatch(cur, patch)
	if err != nil {
		s.mu.Unlock()
		return host.CapabilitiesSnapshot{}, err
	}
	// Persist into config.json when present; otherwise (fresh mobile install /
	// cloud-only mode with only providers.json) persist into the sidecar
	// capabilities.json so switches like callMe/videoWatch/screenCapture survive restarts.
	// Never silently ignore path resolution or non-NotExist stat errors.
	path, pErr := s.provider.ResolvedPath()
	if pErr != nil {
		s.mu.Unlock()
		return host.CapabilitiesSnapshot{}, fmt.Errorf("resolve config path: %w", pErr)
	}
	if _, statErr := os.Stat(path); statErr == nil {
		if err := s.provider.SaveSystemCapabilities(next); err != nil {
			s.mu.Unlock()
			return host.CapabilitiesSnapshot{}, fmt.Errorf("save systemCapabilities: %w", err)
		}
		// Clean up any obsolete sidecar once config.json is authoritative so
		// deleting config.json later cannot silently resurrect stale sidecar data.
		_ = s.provider.RemoveSystemCapabilitiesSidecar()
	} else if os.IsNotExist(statErr) {
		if err := s.provider.SaveSystemCapabilitiesSidecar(next); err != nil {
			s.mu.Unlock()
			return host.CapabilitiesSnapshot{}, fmt.Errorf("save capabilities sidecar: %w", err)
		}
	} else {
		s.mu.Unlock()
		return host.CapabilitiesSnapshot{}, fmt.Errorf("stat local config: %w", statErr)
	}
	s.publishCaps(next)
	init, lastErr := s.probeMcp()
	s.setMCPState(init, lastErr)
	if s.reminders != nil {
		s.reminders.ReconcileEnabled()
	}
	publish := mcp.PublishCommit{}
	if s.mcpServer != nil {
		publish = s.mcpServer.CommitPublish()
	}
	s.mu.Unlock()
	if s.mcpRegistry != nil {
		s.mcpRegistry.Refresh()
	}
	publish.Finish()
	s.notifyFunChanged()
	snap := s.Capabilities()
	s.emit("system.capabilities", map[string]any{"changed": true})
	return snap, nil
}

func (s *shellSystemHost) probeMcp() (initialized bool, lastErr string) {
	if s.mcpClient == nil {
		return s.MCPState()
	}
	if name, _, _ := s.mcpClient.ServerInfo(); name == "" {
		_, prev := s.MCPState()
		return false, prev
	}
	return true, ""
}

func (s *shellSystemHost) addOnFunChanged(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	s.onFunChangedFns = append(s.onFunChangedFns, fn)
	s.mu.Unlock()
}

func (s *shellSystemHost) notifyFunChanged() {
	s.mu.Lock()
	legacy := s.onFunChanged
	fns := append([]func(){}, s.onFunChangedFns...)
	s.mu.Unlock()
	if legacy != nil {
		legacy()
	}
	for _, fn := range fns {
		fn()
	}
}

func (s *shellSystemHost) setBridge(b *host.Bridge) {
	s.bridge.Store(b)
}

func (s *shellSystemHost) emit(event string, data any) {
	if b := s.bridge.Load(); b != nil {
		b.EmitEvent(event, data)
	}
}

func (s *shellSystemHost) emitRemindersChanged(list []system.Reminder) {
	s.emit("reminder.changed", map[string]any{"total": len(list)})
}

func (s *shellSystemHost) emitDeliveryFailed(string) {
	s.emit("reminder.deliveryFailed", map[string]any{"failed": true})
}

func (s *shellSystemHost) remindersDisabledByConfig() error {
	if s.configInvalid {
		return fmt.Errorf("local config is invalid (%s): fix the file and restart the app before changing reminders", s.configProblem)
	}
	return nil
}

func (s *shellSystemHost) ListReminders() []system.Reminder {
	if s.configInvalid {
		return []system.Reminder{}
	}
	return s.reminders.List()
}

func (s *shellSystemHost) CreateReminder(in system.CreateInput) (system.Reminder, error) {
	if err := s.remindersDisabledByConfig(); err != nil {
		return system.Reminder{}, err
	}
	return s.reminders.Create(in)
}

func (s *shellSystemHost) UpdateReminder(id string, patch system.ReminderPatch) (system.Reminder, error) {
	if err := s.remindersDisabledByConfig(); err != nil {
		return system.Reminder{}, err
	}
	return s.reminders.Update(id, patch)
}

func (s *shellSystemHost) DeleteReminder(id string) error {
	if err := s.remindersDisabledByConfig(); err != nil {
		return err
	}
	return s.reminders.Delete(id)
}

func (s *shellSystemHost) RetryReminder(id string) (system.Reminder, error) {
	if err := s.remindersDisabledByConfig(); err != nil {
		return system.Reminder{}, err
	}
	return s.reminders.RetryDelivery(id)
}

func (s *shellSystemHost) RequestPermission(name string) (string, error) {
	if s.scopeHost == nil {
		return "unavailable", errors.New("host unavailable")
	}
	return s.scopeHost.RequestPermission(name)
}

func (s *shellSystemHost) CaptureScreen(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	sc := s.currentCaps()
	if !sc.ScreenCapture.Enabled {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrDisabled,
			Message: "看屏功能未开启，请先在「系统能力」中打开「看屏」开关",
		}
	}
	capSnap := s.Capabilities().Capabilities.ScreenCapture
	if !capSnap.Supported {
		reason := strings.TrimSpace(capSnap.Reason)
		if reason == "" {
			reason = "当前平台/会话不支持屏幕捕获"
		}
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: reason,
		}
	}
	if s.scopeHost == nil {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrUnsupported,
			Message: "屏幕捕获不可用（宿主未就绪）",
		}
	}
	if req.MaxWidth <= 0 {
		req.MaxWidth = sc.ScreenCapture.MaxWidth
	}
	if req.JPEGQuality <= 0 {
		req.JPEGQuality = sc.ScreenCapture.JPEGQuality
	}
	return s.scopeHost.CaptureScreen(ctx, req)
}
