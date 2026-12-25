package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
)

const uiCallTimeout = 5 * time.Second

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
// ScopeHost logic can be unit tested without GTK/GUI.
type scopeOps struct {
	post                          func(fn func()) bool
	showNotification              func(n core.Notification, done func(bool)) error
	notificationPermission        func(done func(core.NotificationPermission))
	requestNotificationPermission func(done func(core.NotificationPermission))
	permissionStatus              func(p core.Permission, done func(core.PermissionStatus))
	requestPermission             func(p core.Permission, done func(core.PermissionStatus))
	openPermissionSettings        func(p core.Permission, done func(bool))
	openURL                       func(u string, done func(bool))
	readClipboard                 func(done func(string))
	setClipboard                  func(text string, done func(core.ClipboardWrite))
	keepAwake                     func(reason string, opts core.KeepAwakeOptions) func()
	trayVisible                   func() bool
}

func opsFromScope(cx *core.Scope, trayVisible func() bool) scopeOps {
	return scopeOps{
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
		openURL: func(u string, done func(bool)) {
			cx.OpenURL(u, done)
		},
		readClipboard: func(done func(string)) {
			cx.ReadClipboard(done)
		},
		setClipboard: func(text string, done func(core.ClipboardWrite)) {
			cx.SetClipboard(text, core.ClipboardOptions{Done: done})
		},
		keepAwake: func(reason string, opts core.KeepAwakeOptions) func() {
			return cx.KeepAwake(reason, opts)
		},
		trayVisible: trayVisible,
	}
}

// ScopeHost bridges host.Backend calls onto the NSGo engine goroutine via Post
// and caches latest permission states for synchronous capability snapshots.
type ScopeHost struct {
	mu      sync.RWMutex
	ops     *scopeOps
	perms   map[string]string
	release func()
	timeout time.Duration

	capsFn func() host.CapabilitiesSnapshot
}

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

func (h *ScopeHost) getOps() (*scopeOps, error) {
	h.mu.RLock()
	ops := h.ops
	h.mu.RUnlock()
	if ops == nil || ops.post == nil {
		return nil, errors.New("desktop host scope not attached")
	}
	return ops, nil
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

// TrayVisible returns the last tray-visibility snapshot. The tray Signal is
// only read on the engine goroutine (see makeApp); callers on HTTP/bridge
// goroutines must never call Tray.Visible() directly.
func (h *ScopeHost) TrayVisible() bool {
	h.mu.RLock()
	ops := h.ops
	h.mu.RUnlock()
	if ops != nil && ops.trayVisible != nil {
		return ops.trayVisible()
	}
	return false
}

// RefreshPermissions asynchronously queries all tracked permissions and caches them.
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

// Notify delivers a full notification (title/body/id/silent/sound). A
// notification the OS did not take (ShowNotification done(false), e.g. no
// notification daemon, permission denied) is reported as an error so callers
// do not treat it as shown.
func (h *ScopeHost) Notify(req host.NotifyRequest) (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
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
		soundName := strings.TrimSpace(req.SoundName)
		if soundName == "" {
			soundName = defaultNotificationSound
		}
		n.Sound = core.NotificationSound{Name: soundName}
	}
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
		return false, errors.New("desktop scope disposed")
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

const defaultNotificationSound = "message-new-instant"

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
		return "unknown", errors.New("desktop scope disposed")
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
		return "unknown", errors.New("desktop scope disposed")
	}
	select {
	case st := <-ch:
		h.setCachedPerm("notifications", st)
		return st, nil
	case <-time.After(h.timeout):
		return "unknown", errors.New("requestNotificationPermission timed out")
	}
}

func (h *ScopeHost) PermissionStatus(name string) (string, error) {
	if name == "notifications" {
		return h.NotificationPermission()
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
		return "unknown", errors.New("desktop scope disposed")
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
		return "unknown", errors.New("desktop scope disposed")
	}
	select {
	case st := <-ch:
		h.setCachedPerm(name, st)
		return st, nil
	case <-time.After(h.timeout):
		return "unknown", errors.New("requestPermission timed out")
	}
}

func (h *ScopeHost) OpenPermissionSettings(name string) (bool, error) {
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
		return false, errors.New("desktop scope disposed")
	}
	select {
	case opened := <-ch:
		return opened, nil
	case <-time.After(h.timeout):
		return false, errors.New("openPermissionSettings timed out")
	}
}

func (h *ScopeHost) OpenURL(u string) (bool, error) {
	if err := core.CheckURL(u); err != nil {
		return false, err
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
		return false, errors.New("desktop scope disposed")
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
		return "", errors.New("desktop scope disposed")
	}
	select {
	case text := <-ch:
		return text, nil
	case <-time.After(h.timeout):
		return "", errors.New("clipboard read timed out")
	}
}

// ClipboardWrite writes text and waits for NSGo's write result. ClipboardFailed
// is reported as an error; ClipboardWritten/ClipboardRequested mean the write
// was accepted (Requested: the platform does not report completion).
func (h *ScopeHost) ClipboardWrite(text string) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	ch := make(chan core.ClipboardWrite, 1)
	posted := ops.post(func() {
		if ops.setClipboard == nil {
			ch <- core.ClipboardFailed
			return
		}
		ops.setClipboard(text, func(w core.ClipboardWrite) {
			ch <- w
		})
	})
	if !posted {
		return errors.New("desktop scope disposed")
	}
	select {
	case w := <-ch:
		if w == core.ClipboardFailed {
			return errors.New("clipboard write failed")
		}
		return nil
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
		return errors.New("desktop scope disposed")
	}
	select {
	case <-done:
		return nil
	case <-time.After(h.timeout):
		return errors.New("keepAwake timed out")
	}
}

func (h *ScopeHost) Capabilities() host.CapabilitiesSnapshot {
	if h.capsFn != nil {
		return h.capsFn()
	}
	return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: host.CurrentPlatform()}
}

// buildCapabilitiesSnapshot is a pure helper constructing the full
// CapabilitiesSnapshot from current config, reminders, MCP state, and cached permissions.
func buildCapabilitiesSnapshot(
	platform string,
	sc config.SystemCapabilities,
	remindersCount int,
	nextAt string,
	mcpInitialized bool,
	mcpToolCount int,
	mcpLastErr string,
	perms map[string]string,
	trayVisible bool,
) host.CapabilitiesSnapshot {
	if platform == "" {
		platform = host.CurrentPlatform()
	}
	pCopy := make(map[string]string, len(allPermissionNames))
	for _, k := range allPermissionNames {
		if v, ok := perms[k]; ok && v != "" {
			pCopy[k] = v
		} else {
			pCopy[k] = "unknown"
		}
	}
	notifPerm := pCopy["notifications"]
	// Permissions not yet queried stay "unknown" rather than being reported as
	// not-gated/unavailable; NSGo reports not-gated itself on platforms without
	// the permission.
	screenPerm := pCopy["screenRecording"]
	inputPerm := pCopy["accessibility"]

	return host.CapabilitiesSnapshot{
		Version:  host.FormatVersion,
		Platform: platform,
		Capabilities: host.CapabilitiesMap{
			ScreenCapture: host.ScreenCaptureCap{
				Supported:           false,
				Enabled:             sc.ScreenCapture.Enabled,
				Permission:          screenPerm,
				Modes:               []string{},
				FPS:                 sc.ScreenCapture.FPS,
				MaxWidth:            sc.ScreenCapture.MaxWidth,
				JPEGQuality:         sc.ScreenCapture.JPEGQuality,
				AutoIncludeInVision: sc.ScreenCapture.AutoIncludeInVision,
				Mode:                sc.ScreenCapture.Mode,
				Reason:              "P3-P1 未交付",
			},
			InputControl: host.InputControlCap{
				Supported:           false,
				Enabled:             sc.InputControl.Enabled,
				Permission:          inputPerm,
				Hotkey:              sc.InputControl.Hotkey,
				HotkeyState:         "unsupported",
				Reason:              "P3-P2 未交付",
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
		},
		Permissions: pCopy,
	}
}

// reminderMCPAdapter adapts *system.ReminderService to mcp.ReminderBackend.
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

// shellSystemHost wires appserver.SystemHost to config persistence, reminders,
// built-in MCP server, and ScopeHost.
type shellSystemHost struct {
	provider       config.LocalConfigProvider
	capsHolder     *atomic.Pointer[config.SystemCapabilities]
	reminders      *system.ReminderService
	mcpRegistry    *mcp.Registry
	mcpServer      *mcp.Server
	mcpClient      *mcp.Client
	mcpInitialized bool
	mcpLastErr     string
	scopeHost      *ScopeHost
	platform       string

	mu     sync.Mutex
	bridge atomic.Pointer[host.Bridge]
}

var _ appserver.SystemHost = (*shellSystemHost)(nil)

// emitReminderChanged is installed in main once the system host exists; the
// reminder service's OnChange callback calls it to notify an open page.
var emitReminderChanged = func([]system.Reminder) {}

func (s *shellSystemHost) currentCaps() config.SystemCapabilities {
	if p := s.capsHolder.Load(); p != nil {
		return *p
	}
	return config.DefaultSystemCapabilities()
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
	return buildCapabilitiesSnapshot(
		s.platform,
		sc,
		len(list),
		s.reminders.NextTriggerAt(),
		s.mcpInitialized,
		toolCount,
		s.mcpLastErr,
		perms,
		trayVis,
	)
}

func (s *shellSystemHost) UpdateCapabilities(patch map[string]any) (host.CapabilitiesSnapshot, error) {
	s.mu.Lock()
	cur := s.currentCaps()
	next, err := appserver.ApplyCapabilitiesPatch(cur, patch)
	if err != nil {
		s.mu.Unlock()
		return host.CapabilitiesSnapshot{}, err
	}
	// Persist first: if the config file cannot be written, fail the request so
	// the UI does not show "saved" while the value would be lost on restart.
	if err := s.provider.SaveSystemCapabilities(next); err != nil {
		s.mu.Unlock()
		return host.CapabilitiesSnapshot{}, fmt.Errorf("save systemCapabilities: %w", err)
	}
	cp := next
	s.capsHolder.Store(&cp)
	s.mcpInitialized, s.mcpLastErr = s.probeMcp()
	s.mu.Unlock()

	if s.mcpRegistry != nil {
		s.mcpRegistry.Refresh()
	}
	if s.mcpServer != nil {
		s.mcpServer.Refresh()
	}
	snap := s.Capabilities()
	s.emit("system.capabilities", snap)
	return snap, nil
}

// probeMcp reports the live state of the shared built-in MCP client (the same
// client sessions use): whether the handshake succeeded and the last error.
func (s *shellSystemHost) probeMcp() (initialized bool, lastErr string) {
	if s.mcpClient == nil {
		return s.mcpInitialized, s.mcpLastErr
	}
	if name, _, _ := s.mcpClient.ServerInfo(); name == "" {
		return false, s.mcpLastErr
	}
	if s.mcpLastErr != "" {
		// The startup probe recorded an error (e.g. tools/list); the client is
		// initialized now, so clear it when the handshake metadata is present.
		return true, ""
	}
	return true, ""
}

// setBridge registers the WebView bridge so capability changes can be pushed to
// an open page as native events.
func (s *shellSystemHost) setBridge(b *host.Bridge) {
	s.bridge.Store(b)
}

func (s *shellSystemHost) emit(event string, data any) {
	if b := s.bridge.Load(); b != nil {
		b.EmitEvent(event, data)
	}
}

// emitCapabilitiesChanged pushes the current capabilities snapshot to the page
// as a "system.capabilities" event so open SystemView/RemindersView refresh.
func (s *shellSystemHost) emitCapabilitiesChanged() {
	s.emit("system.capabilities", s.Capabilities())
}

// emitRemindersChanged pushes the reminder list to the page as a
// "reminder.changed" event.
func (s *shellSystemHost) emitRemindersChanged(list []system.Reminder) {
	if list == nil {
		list = []system.Reminder{}
	}
	s.emit("reminder.changed", map[string]any{"items": list, "total": len(list)})
}

func (s *shellSystemHost) ListReminders() []system.Reminder {
	return s.reminders.List()
}

func (s *shellSystemHost) CreateReminder(in system.CreateInput) (system.Reminder, error) {
	return s.reminders.Create(in)
}

func (s *shellSystemHost) UpdateReminder(id string, patch system.ReminderPatch) (system.Reminder, error) {
	return s.reminders.Update(id, patch)
}

func (s *shellSystemHost) DeleteReminder(id string) error {
	return s.reminders.Delete(id)
}

func (s *shellSystemHost) RequestPermission(name string) (string, error) {
	if s.scopeHost == nil {
		return "unavailable", errors.New("desktop host unavailable")
	}
	return s.scopeHost.RequestPermission(name)
}
