package main

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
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

type ScopeHost struct {
	profiles         profileRuntime
	contacts         *contactLedger
	dialogs          atomic.Int32
	contactSync      sync.Mutex
	media            appserver.MediaLeases
	audioMu          sync.Mutex
	mediaEvent       func(string, any)
	consumedCalls    map[string]int64 // action ID -> expiry, guarded by mu
	lastAudio        appserver.Lease  // guarded by audioMu
	authorization    func(int)
	broker           *host.PermissionBroker
	voiceUnavailable bool
	ttsUnavailable   bool
	publicSystem     *shellSystemHost
	transferOverlay  *mobilePetOverlayController
	uiProof          string
	bridgeTicket     string
	server           *appserver.Server
	policyDir        string
	permissionEvents chan host.GrantState
	requestDecision  func(any)
	mu               sync.RWMutex
	ops              *scopeOps
	perms            map[string]string
	release          func()
	timeout          time.Duration
	picked           *appserver.PickedStore
	nativeBridge     *platform.NativeBridge
	capsFn           func() host.CapabilitiesSnapshot
	stageHub         *StageStateHub
	petControlFn     func(host.PetControlRequest) (host.PetStatus, error)
	petHandFn        func(host.PetHandRequest) (host.PetHandResult, error)
	hotKeyFn         func(host.HotKeyUpdateRequest) ([]host.HotKeyCap, error)
	widgetCtrl       *mobileWidgetController
	watchMu          sync.Mutex
	watchRevision    uint64
	videoWatchCtrl   *mobileVideoWatchController
	mobileScreenCtrl *mobileScreenCommentaryController
	dropQueuedEvent  func(event string)
	updateMu         sync.Mutex
	lastFoundUpdate  *updater.Update
	candidate        updateCandidate
	updates          *updateGate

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
	_ host.Backend              = (*ScopeHost)(nil)
	_ host.DeviceBackend        = (*ScopeHost)(nil)
	_ host.MediaPickerBackend   = (*ScopeHost)(nil)
	_ host.AppUpdateBackend     = (*ScopeHost)(nil)
	_ host.NativeUpdaterBackend = (*ScopeHost)(nil)
	_ host.AndroidHostBackend   = (*ScopeHost)(nil)
	_ host.StageSyncBackend     = (*ScopeHost)(nil)
	_ host.PetControlBackend    = (*ScopeHost)(nil)
	_ host.PetHandBackend       = (*ScopeHost)(nil)
	_ host.HotKeyBackend        = (*ScopeHost)(nil)
	_ host.OverlayBackend       = (*ScopeHost)(nil)
	_ host.WidgetBackend        = (*ScopeHost)(nil)
	_ host.PipBackend           = (*ScopeHost)(nil)
	_ host.VideoWatchBackend    = (*ScopeHost)(nil)
	_ host.MobileScreenBackend  = (*ScopeHost)(nil)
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
	// Partial hosts (e.g. URL-only surfaces) cannot run a permission probe.
	if ops.post != nil && ops.notificationPermission != nil && ops.permissionStatus != nil {
		go h.RefreshPermissions()
	}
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
	if ctrl != nil {
		ctrl.mu.Lock()
		ctrl.media = &h.media
		ctrl.mu.Unlock()
	}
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
		before := hub.Snapshot()
		if !hub.applyPatch(payload) {
			return errContact
		}
		if payload.Focus != nil && *payload.Focus != before.Focus || payload.Recording != nil && *payload.Recording != before.Recording || payload.InCall != nil && *payload.InCall != before.InCall {
			h.syncContactBusy()
		}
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
	prev := h.perms[name]
	h.perms[name] = status
	denied := status == "denied" || status == "blocked" || (prev == "granted" && (status == "prompt" || status == "not-asked"))
	if name == "microphone" || name == "camera" {
		resource := name
		if resource == "microphone" {
			resource = "mic"
		}
		if denied || status == "granted" || status == "not-gated" {
			h.media.SetDenied(resource, denied)
		}
	}
	h.mu.Unlock()
	if name == "notifications" && prev == "granted" && denied {
		h.revokeQuotes()
	}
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

func (h *ScopeHost) Capabilities() host.CapabilitiesSnapshot {
	if h.capsFn != nil {
		return h.capsFn()
	}
	return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: host.CurrentPlatform()}
}

// postAndWait schedules fn on the NSGo engine goroutine and waits for its
// callback value or timeout, returning the exact disposed/timeout errors
// expected by ScopeHost callers.
func postAndWait[T any](h *ScopeHost, timeout time.Duration, timeoutMsg string, fn func(ops *scopeOps, done func(T))) (T, error) {
	return postAndWaitContext(context.Background(), h, timeout, timeoutMsg, fn)
}

func postAndWaitContext[T any](ctx context.Context, h *ScopeHost, timeout time.Duration, timeoutMsg string, fn func(ops *scopeOps, done func(T))) (T, error) {
	var zero T
	ops, err := h.getOps()
	if err != nil {
		return zero, err
	}
	ch := make(chan T, 1)
	if !ops.post(func() {
		if ctx.Err() == nil {
			fn(ops, func(v T) { ch <- v })
		}
	}) {
		return zero, errors.New("host scope disposed")
	}
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case v := <-ch:
		return v, nil
	case <-time.After(timeout):
		return zero, errors.New(timeoutMsg)
	}
}

// Count overlapping OS dialogs, including the broker and legacy paths.
// The callback posts to the owning graph, so workers never touch signals.
func (h *ScopeHost) authorizing() func() {
	h.mu.RLock()
	change := h.authorization
	h.mu.RUnlock()
	h.dialogs.Add(1)
	if change != nil {
		change(1)
	}
	go h.syncContactBusy()
	return func() {
		h.dialogs.Add(-1)
		if change != nil {
			change(-1)
		}
		go h.syncContactBusy()
	}
}
