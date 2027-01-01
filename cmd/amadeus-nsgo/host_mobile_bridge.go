package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// --- AndroidHostBackend (delegates to internal/platform.NativeBridge) ---

func (h *ScopeHost) supportsEnvelopeV2() bool {
	if host.CurrentPlatform() != "android" {
		return true
	}
	nb := h.getNativeBridge()
	return nb != nil && nb.HostBridgeV2()
}

func (h *ScopeHost) HasAndroidHost() bool {
	nb := h.getNativeBridge()
	return nb != nil && nb.HasEmbeddedHost()
}

func (h *ScopeHost) callAndroidHost(method string, payload any, dst any) error {
	return h.callAndroidContext(context.Background(), method, payload, dst)
}
func (h *ScopeHost) callAndroidContext(ctx context.Context, method string, payload, dst any) error {
	nb := h.getNativeBridge()
	if nb == nil {
		return errors.New("android host bridge unavailable")
	}
	type res struct {
		raw []byte
		err error
	}
	ch := make(chan res, 1)
	timeout := h.timeout
	if method == "permissions.request/v1" || method == "permissions.openSettings/v1" {
		defer h.authorizing()()
		timeout = 125 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	hostWait := time.Duration(0)
	if timeout != h.timeout {
		hostWait = timeout
	}
	nb.CallHostContext(ctx, method, payload, hostWait, func(raw []byte, err error) {
		ch <- res{raw: raw, err: err}
	})
	select {
	case r := <-ch:
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.err != nil {
			return r.err
		}
		if dst != nil && len(r.raw) > 0 {
			return json.Unmarshal(r.raw, dst)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *ScopeHost) AlarmSync(alarms []host.AlarmRecord) (host.AlarmCapabilities, error) {
	return h.AlarmSyncFor(h.quoteSubject(), alarms)
}

func (h *ScopeHost) AlarmSyncFor(subject string, alarms []host.AlarmRecord) (host.AlarmCapabilities, error) {
	var out host.AlarmCapabilities
	if subject != h.quoteSubject() {
		return out, errors.New("闹钟所属会话已结束")
	}
	if !h.HasAndroidHost() {
		return out, nil
	}
	err := h.callAndroidHost("alarm.sync", map[string]any{"alarms": alarms, "subject": subject}, &out)
	return out, err
}

func (h *ScopeHost) AlarmCapabilities() (host.AlarmCapabilities, error) {
	var out host.AlarmCapabilities
	if !h.HasAndroidHost() {
		return out, nil
	}
	subject := h.quoteSubject()
	err := h.callAndroidHost("alarm.capabilities", map[string]any{"subject": subject}, &out)
	if subject != h.quoteSubject() {
		return host.AlarmCapabilities{}, errContact
	}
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

// The Android ledger commits consumed before replying. Keep the same
// one-way transition here if a duplicate bridge result races a foreground pull.
func (h *ScopeHost) claimPendingCall(call host.IncomingCallPayload, now int64) bool {
	if !call.Local || !call.Pending || !call.Answered || call.OccurrenceID == "" ||
		call.InvitationID == "" || call.ActionID == "" || call.ExpiresAt <= now || call.ExpiresAt > now+60_000 {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.consumedCalls == nil {
		h.consumedCalls = make(map[string]int64)
	}
	for id, expires := range h.consumedCalls {
		if expires <= now {
			delete(h.consumedCalls, id)
		}
	}
	if _, consumed := h.consumedCalls[call.ActionID]; consumed {
		return false
	}
	h.consumedCalls[call.ActionID] = call.ExpiresAt
	return true
}

func (h *ScopeHost) ConsumePendingCall() (*host.IncomingCallPayload, error) {
	nb := h.getNativeBridge()
	if nb == nil {
		return &host.IncomingCallPayload{Pending: false}, nil
	}
	// An older Android host treats every alarm.sync as full replacement.
	// Never send it a command without an alarms array.
	caps, err := h.AlarmCapabilities()
	if err != nil {
		return nil, err
	}
	if subject := h.quoteSubject(); subject != "" && caps.LocalAppointments {
		var local host.IncomingCallPayload
		if err := h.callAndroidHost("alarm.sync", map[string]any{"subject": subject, "consumePending": true}, &local); err != nil {
			return nil, err
		}
		if subject != h.quoteSubject() {
			return nil, errContact
		}
		if local.Pending && local.Local {
			if !h.claimPendingCall(local, time.Now().UnixMilli()) {
				return &host.IncomingCallPayload{}, nil
			}
			local.Message = ""
			return &local, nil
		}
	}
	if pending := nb.ConsumePendingCall(); pending != nil {
		return &host.IncomingCallPayload{
			Pending:  true,
			Message:  "",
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
	defer h.authorizing()()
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
	defer h.authorizing()()
	if h.HasAndroidHost() {
		cur, _ := h.OverlayPermission()
		if cur.Status == "granted" {
			return host.OverlayPermissionResult{Status: "granted", Supported: true, Opened: false}, nil
		}
		// L3: Prefer system ACTION_MANAGE_OVERLAY_PERMISSION by default so
		// Settings.canDrawOverlays matches the toggled page directly.
		opened, err := h.OpenOverlaySettings(true)
		if err != nil {
			return host.OverlayPermissionResult{}, err
		}
		if opened {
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
	defer h.authorizing()()
	if h.HasAndroidHost() {
		var out struct {
			Opened bool `json:"opened"`
		}
		err := h.callAndroidHost("overlay.openSettings", map[string]any{"preferSystem": preferSystem}, &out)
		return out.Opened, err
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

func (h *ScopeHost) SyncAppointment(subject string, a host.Appointment) (host.AlarmCapabilities, error) {
	var out host.AlarmCapabilities
	if subject == "" || subject != h.quoteSubject() || !h.HasAndroidHost() || a.OccurrenceID == "" || a.InvitationID == "" || a.ActionID == "" ||
		a.OccurrenceID == a.InvitationID || a.InvitationID == a.ActionID || a.ActionID == a.OccurrenceID ||
		(a.Op != "book" && a.Op != "cancel" && a.Op != "connected") {
		return out, errContact
	}
	if a.Op == "book" && (a.TriggerAt <= time.Now().UnixMilli() || a.Zone == "" || a.Method != "notification" && a.Method != "call") {
		return out, errContact
	}
	caps, err := h.AlarmCapabilities()
	if err != nil || !caps.LocalAppointments || subject != h.quoteSubject() {
		return out, errContact
	}
	err = h.callAndroidHost("alarm.sync", map[string]any{"subject": subject, "appointment": a}, &out)
	if subject != h.quoteSubject() {
		return host.AlarmCapabilities{}, errContact
	}
	return out, err
}
