package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
)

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
	host *ScopeHost
	svc  *system.ReminderService
}

func (a reminderMCPAdapter) CreateReminder(in mcp.ReminderCreateParams) (mcp.ReminderItem, error) {
	subject := a.host.quoteSubject()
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
	a.host.ownReminder(r.ID, subject)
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
	err := a.svc.Delete(id)
	if err == nil {
		a.host.forgetReminder(id)
	}
	return err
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

	petStatusFn     func() *host.PetCap
	widgetStatusFn  func() *host.WidgetCap
	videoWatchFn    func() *host.VideoWatchCap
	hotkeysFn       func() []host.HotKeyCap
	screenCapFn     func(platformName, screenPerm string) screenCaptureCapability
	petBubbleState  func() petBubbleRuntimeStatus
	petCallState    func() petCallRuntimeStatus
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
	if s.scopeHost != nil && s.scopeHost.broker != nil {
		s.scopeHost.broker.Invalidate("configuration")
	} else {
		s.emit("system.capabilities", map[string]any{"changed": true})
	}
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
	fns := append([]func(){}, s.onFunChangedFns...)
	s.mu.Unlock()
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
	subject := s.scopeHost.quoteSubject()
	r, err := s.reminders.Create(in)
	if err == nil {
		s.scopeHost.ownReminder(r.ID, subject)
	}
	return r, err
}

func (s *shellSystemHost) UpdateReminder(id string, patch system.ReminderPatch) (system.Reminder, error) {
	if err := s.remindersDisabledByConfig(); err != nil {
		return system.Reminder{}, err
	}
	subject := s.scopeHost.quoteSubject()
	if hub := s.scopeHost.quoteHub(); hub != nil {
		hub.mu.RLock()
		if hub.quotes.owners["amadeus:reminder:"+id] != subject {
			subject = ""
		}
		hub.mu.RUnlock()
	}
	r, err := s.reminders.Update(id, patch)
	if err == nil {
		s.scopeHost.forgetReminder(id)
		if r.Enabled {
			s.scopeHost.ownReminder(id, subject)
		}
	}
	return r, err
}

func (s *shellSystemHost) DeleteReminder(id string) error {
	if err := s.remindersDisabledByConfig(); err != nil {
		return err
	}
	err := s.reminders.Delete(id)
	if err == nil {
		s.scopeHost.forgetReminder(id)
	}
	return err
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
	if !sc.ScreenCapture.Enabled || (s.scopeHost != nil && s.scopeHost.broker != nil && !s.scopeHost.broker.Discoverable("screen.look")) {
		return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
			Code:    host.ScreenCaptureErrDisabled,
			Message: "看屏功能未开启，请先在「系统能力」中打开「看屏」开关",
		}
	}
	capSnap := s.screenCaptureCapOnly(sc)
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
	req.Epoch = 0 // Only the local commentary controller can own a projection epoch.
	// HTTP callers have a transport token, but still need consent for each frame.
	if s.scopeHost.broker != nil {
		req.KeepSession = false
		args, err := json.Marshal(req)
		if err != nil {
			return host.ScreenCaptureResult{}, err
		}
		if _, allowed := s.scopeHost.prepareTool(ctx, "self.screen.capture", args); !allowed {
			return host.ScreenCaptureResult{}, &host.ScreenCaptureError{Code: host.ScreenCaptureErrDenied, Message: "此次看屏未获同意，请在本机核对授权"}
		}
	}
	return s.scopeHost.CaptureScreen(ctx, req)
}
