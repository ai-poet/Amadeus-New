package platform

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
)

// NativeAlarm mirrors amadeus-system/src/app/platform/nativeAlarm.ts.
type NativeAlarm struct {
	ID         string `json:"id"`
	Hour       int    `json:"hour"`
	Minute     int    `json:"minute"`
	RepeatDays string `json:"repeatDays"`
	Message    string `json:"message"`
	Enabled    bool   `json:"enabled"`
}

// AlarmCapabilities exposes Android exactAlarm and fullScreenIntent permission gates honestly.
type AlarmCapabilities struct {
	ExactAlarm       bool `json:"exactAlarm"`
	FullScreenIntent bool `json:"fullScreenIntent"`
}

// IncomingCall mirrors amadeus-system/src/app/platform/fullScreenCall.ts.
type IncomingCall struct {
	Message  string `json:"message"`
	Source   string `json:"source"`
	AlarmID  string `json:"alarmId"`
	Answered bool   `json:"answered,omitempty"`
}

// AudioBackgroundStatus mirrors amadeus-system/src/app/platform/audioBackground.ts.
type AudioBackgroundStatus struct {
	Running                   bool   `json:"running"`
	Capturing                 bool   `json:"capturing,omitempty"`
	BatteryOptimizationExempt bool   `json:"batteryOptimizationExempt"`
	Manufacturer              string `json:"manufacturer"`
}

// PcmFramePayload mirrors Android AudioBackgroundService's 16kHz/60ms PCM frames.
type PcmFramePayload struct {
	Data    string `json:"data"`
	Samples int    `json:"samples"`
}

// OemProfile describes Android vendor-specific battery/autostart guidance pages.
type OemProfile struct {
	Vendor           string `json:"vendor"`
	HasAutostartPage bool   `json:"hasAutostartPage"`
	HasPopupPage     bool   `json:"hasPopupPage"`
}

// PipStatus mirrors Android MainActivity Picture-in-Picture state.
type PipStatus struct {
	OK        bool `json:"ok"`
	Supported bool `json:"supported"`
	Enabled   bool `json:"enabled"`
	InCall    bool `json:"inCall"`
	Active    bool `json:"active"`
}

// UsageStatsSnapshot mirrors Android UsageStatsWatcher status/update events.
type UsageStatsSnapshot struct {
	Supported         bool             `json:"supported"`
	Enabled           bool             `json:"enabled"`
	Permission        string           `json:"permission"`
	PermissionGranted bool             `json:"permissionGranted"`
	Running           bool             `json:"running"`
	CurrentPackage    string           `json:"currentPackage"`
	CurrentAppName    string           `json:"currentAppName"`
	IsVideoApp        bool             `json:"isVideoApp"`
	ContinuousSeconds int64            `json:"continuousSeconds"`
	TodayVideoSeconds int64            `json:"todayVideoSeconds"`
	TodayPerApp       map[string]int64 `json:"todayPerAppSeconds,omitempty"`
	Thresholds        []int            `json:"thresholds,omitempty"`
	DayKey            string           `json:"dayKey,omitempty"`
}

// UsageStatsThresholdEvent mirrors Android UsageStatsWatcher threshold notifications.
type UsageStatsThresholdEvent struct {
	UsageStatsSnapshot
	ThresholdMinutes  int    `json:"thresholdMinutes"`
	PackageName       string `json:"packageName"`
	AppName           string `json:"appName"`
	ContinuousMinutes int    `json:"continuousMinutes"`
}

const answeredCallIdempotencyWindow = 5 * time.Minute

// NativeBridge unifies standalone NSGo services and Android embedded Gradle host
// (NsgoView CallHost / OnHostEvent / openLink) capabilities.
type NativeBridge struct {
	mu                    sync.Mutex
	cx                    *core.Scope
	pendingCall           *IncomingCall
	lastDeliveredCall     *IncomingCall
	lastDeliveredCallAt   time.Time
	answeredCalls         map[string]time.Time
	pendingDeepLink       string
	callHandlers          []func(IncomingCall)
	linkHandlers          []func(string)
	pipHandlers           []func(bool)
	pcmHandlers           []func(PcmFramePayload)
	errHandlers           []func(string)
	usageUpdateHandlers   []func(UsageStatsSnapshot)
	usageThreshHandlers   []func(UsageStatsThresholdEvent)
	screenEndHandlers     []func(string)
	hostReadyHandlers     []func()
	keepAwakeRel          func()
	hostPresent           bool
	hostPipSupported      bool
	hostPipSupportedKnown bool
	hostCheckedCh         chan struct{}
}

func incomingCallIdempotencyKey(call IncomingCall) string {
	return strings.ToLower(strings.TrimSpace(call.Source)) + "\x00" +
		strings.TrimSpace(call.AlarmID) + "\x00" +
		strings.TrimSpace(call.Message)
}

func (b *NativeBridge) pruneAnsweredCallsLocked(now time.Time) {
	for k, ts := range b.answeredCalls {
		if now.Sub(ts) >= answeredCallIdempotencyWindow {
			delete(b.answeredCalls, k)
		}
	}
	if len(b.answeredCalls) > 64 {
		clear(b.answeredCalls)
	}
}

func (b *NativeBridge) recordDeliveredCallLocked(call IncomingCall, now time.Time) {
	cp := call
	b.lastDeliveredCall = &cp
	b.lastDeliveredCallAt = now
	if call.Answered {
		if b.answeredCalls == nil {
			b.answeredCalls = make(map[string]time.Time)
		}
		b.pruneAnsweredCallsLocked(now)
		b.answeredCalls[incomingCallIdempotencyKey(call)] = now
	}
}

// NewNativeBridge binds to an NSGo scope (cx may be nil in headless unit tests).
func NewNativeBridge(cx *core.Scope) *NativeBridge {
	b := &NativeBridge{
		cx:            cx,
		hostCheckedCh: make(chan struct{}),
		answeredCalls: make(map[string]time.Time),
	}
	if cx == nil {
		close(b.hostCheckedCh)
		return b
	}

	// 1. Cold-launch deep link (e.g. amadeus://call?... or amadeus://chat)
	if opened := mobile.OpenedURL(cx); opened != "" {
		if call, ok := ParseCallLink(opened); ok {
			b.mu.Lock()
			cp := call
			b.pendingCall = &cp
			b.recordDeliveredCallLocked(cp, time.Now())
			b.mu.Unlock()
		} else if target, ok := ParseDeepLinkPath(opened); ok {
			b.pendingDeepLink = target
		}
	}

	// 2. Warm-launch deep link (NsgoView.openLink / OS URL scheme / App Widget tap)
	mobile.OnOpenLinks(cx, func(links []string) {
		for _, link := range links {
			if call, ok := ParseCallLink(link); ok {
				b.deliverIncomingCall(call)
			} else if target, ok := ParseDeepLinkPath(link); ok {
				b.deliverDeepLink(target)
			}
		}
	})

	// 3. Embedded host events (Android Gradle host NsgoView.send(...))
	cx.OnHostEvent("amadeusIncomingCall", func(data any) {
		raw, err := json.Marshal(data)
		if err != nil {
			return
		}
		var call IncomingCall
		if json.Unmarshal(raw, &call) == nil {
			b.deliverIncomingCall(call)
		}
	})
	cx.OnHostEvent("audioBg.pcmFrame", func(data any) {
		raw, err := json.Marshal(data)
		if err != nil {
			return
		}
		var frame PcmFramePayload
		if json.Unmarshal(raw, &frame) == nil && frame.Data != "" {
			b.mu.Lock()
			handlers := append([]func(PcmFramePayload){}, b.pcmHandlers...)
			b.mu.Unlock()
			for _, fn := range handlers {
				fn(frame)
			}
		}
	})
	cx.OnHostEvent("audioBg.captureError", func(data any) {
		msg := ""
		if m, ok := data.(map[string]any); ok {
			if s, ok := m["message"].(string); ok {
				msg = s
			}
		}
		if msg == "" {
			return
		}
		b.mu.Lock()
		handlers := append([]func(string){}, b.errHandlers...)
		b.mu.Unlock()
		for _, fn := range handlers {
			fn(msg)
		}
	})
	cx.OnHostEvent("pip.modeChanged", func(data any) {
		active := false
		if m, ok := data.(map[string]any); ok {
			if v, ok := m["active"].(bool); ok {
				active = v
			}
		}
		b.mu.Lock()
		handlers := append([]func(bool){}, b.pipHandlers...)
		b.mu.Unlock()
		for _, fn := range handlers {
			fn(active)
		}
	})
	cx.OnHostEvent("usageStats.update", func(data any) {
		raw, err := json.Marshal(data)
		if err != nil {
			return
		}
		var snap UsageStatsSnapshot
		if json.Unmarshal(raw, &snap) == nil {
			b.mu.Lock()
			handlers := append([]func(UsageStatsSnapshot){}, b.usageUpdateHandlers...)
			b.mu.Unlock()
			for _, fn := range handlers {
				fn(snap)
			}
		}
	})
	cx.OnHostEvent("usageStats.threshold", func(data any) {
		raw, err := json.Marshal(data)
		if err != nil {
			return
		}
		var ev UsageStatsThresholdEvent
		if json.Unmarshal(raw, &ev) == nil {
			b.mu.Lock()
			handlers := append([]func(UsageStatsThresholdEvent){}, b.usageThreshHandlers...)
			b.mu.Unlock()
			for _, fn := range handlers {
				fn(ev)
			}
		}
	})
	cx.OnHostEvent("screen.sessionEnded", func(data any) {
		reason := ""
		if m, ok := data.(map[string]any); ok {
			if s, ok := m["reason"].(string); ok {
				reason = s
			}
		}
		b.mu.Lock()
		handlers := append([]func(string){}, b.screenEndHandlers...)
		b.mu.Unlock()
		for _, fn := range handlers {
			fn(reason)
		}
	})

	// Probe whether an embedded native host (android-host) is attached.
	cx.CallHost("amadeus.ping", nil, func(res any, err error) {
		var readyCallbacks []func()
		if err == nil {
			pipKnown := false
			pipSupported := false
			if m, ok := res.(map[string]any); ok {
				if v, ok := m["pipSupported"].(bool); ok {
					pipKnown = true
					pipSupported = v
				}
			}
			b.mu.Lock()
			b.hostPresent = true
			if pipKnown {
				b.hostPipSupported = pipSupported
				b.hostPipSupportedKnown = true
			}
			readyCallbacks = append([]func(){}, b.hostReadyHandlers...)
			b.hostReadyHandlers = nil
			b.mu.Unlock()
		}
		close(b.hostCheckedCh)
		for _, fn := range readyCallbacks {
			fn()
		}
	})

	return b
}

// OnAudioBgPCM subscribes to 16kHz PCM frames emitted by Android AudioBackgroundService.
func (b *NativeBridge) OnAudioBgPCM(fn func(PcmFramePayload)) {
	b.mu.Lock()
	b.pcmHandlers = append(b.pcmHandlers, fn)
	b.mu.Unlock()
}

// OnAudioBgError subscribes to captureError events emitted by Android AudioBackgroundService.
func (b *NativeBridge) OnAudioBgError(fn func(string)) {
	b.mu.Lock()
	b.errHandlers = append(b.errHandlers, fn)
	b.mu.Unlock()
}

// HasEmbeddedHost reports whether the native Gradle host (android-host) is attached.
func (b *NativeBridge) HasEmbeddedHost() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hostPresent
}

// HostPipSupported returns the PiP hardware support bit reported by android-host
// during the initial amadeus.ping handshake (known=false if unavailable).
func (b *NativeBridge) HostPipSupported() (supported bool, known bool) {
	if b == nil {
		return false, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hostPipSupported, b.hostPipSupportedKnown
}

// WaitEmbeddedHost waits briefly for the initial amadeus.ping probe to settle
// before reporting whether an embedded host is attached.
func (b *NativeBridge) WaitEmbeddedHost(timeout time.Duration) bool {
	if b.hostCheckedCh != nil {
		select {
		case <-b.hostCheckedCh:
		case <-time.After(timeout):
		}
	}
	return b.HasEmbeddedHost()
}

// OnEmbeddedHostReady invokes fn immediately if android-host is already known
// to be attached, or asynchronously when the initial amadeus.ping probe resolves.
func (b *NativeBridge) OnEmbeddedHostReady(fn func()) {
	if b == nil || fn == nil {
		return
	}
	b.mu.Lock()
	if b.hostPresent {
		b.mu.Unlock()
		fn()
		return
	}
	b.hostReadyHandlers = append(b.hostReadyHandlers, fn)
	b.mu.Unlock()
}

// ParseCallLink decodes amadeus://call?source=...&alarmId=...&message=...&answered=1
func ParseCallLink(raw string) (IncomingCall, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "amadeus") {
		return IncomingCall{}, false
	}
	if !strings.EqualFold(u.Host, "call") && !strings.HasPrefix(strings.ToLower(u.Path), "/call") {
		return IncomingCall{}, false
	}
	q := u.Query()
	ansRaw := strings.TrimSpace(q.Get("answered"))
	answered := ansRaw == "1" || strings.EqualFold(ansRaw, "true")
	return IncomingCall{
		Message:  q.Get("message"),
		Source:   q.Get("source"),
		AlarmID:  q.Get("alarmId"),
		Answered: answered,
	}, true
}

// ParseDeepLinkPath maps non-call amadeus:// deep links (such as widget taps
// amadeus://chat, amadeus://focus, amadeus://voice, amadeus://reminders,
// amadeus://system, amadeus://history) to safe in-app Vue hash routes.
func ParseDeepLinkPath(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "amadeus") {
		return "", false
	}
	route := strings.ToLower(strings.TrimSpace(u.Host))
	if route == "" {
		route = strings.ToLower(strings.Trim(strings.TrimSpace(u.Path), "/"))
		if idx := strings.IndexByte(route, '/'); idx >= 0 {
			route = route[:idx]
		}
	}
	switch route {
	case "", "chat", "stage":
		return "/chat", true
	case "focus":
		return "/chat", true
	case "voice":
		return "/voice", true
	case "reminders":
		return "/reminders", true
	case "system":
		return "/system", true
	case "history":
		return "/history", true
	case "settings":
		return "/settings", true
	case "permissions":
		return "/permissions", true
	default:
		return "", false
	}
}

func (b *NativeBridge) deliverDeepLink(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	b.mu.Lock()
	handlers := append([]func(string){}, b.linkHandlers...)
	if len(handlers) == 0 {
		b.pendingDeepLink = path
	}
	b.mu.Unlock()
	for _, fn := range handlers {
		fn(path)
	}
}

// OnDeepLink subscribes to non-call amadeus:// deep links (e.g. widget taps)
// and replays any cold-launch link immediately.
func (b *NativeBridge) OnDeepLink(fn func(string)) {
	b.mu.Lock()
	b.linkHandlers = append(b.linkHandlers, fn)
	pending := b.pendingDeepLink
	b.pendingDeepLink = ""
	b.mu.Unlock()
	if pending != "" {
		fn(pending)
	}
}

// OnPipModeChanged subscribes to Android MainActivity Picture-in-Picture transitions.
func (b *NativeBridge) OnPipModeChanged(fn func(bool)) {
	b.mu.Lock()
	b.pipHandlers = append(b.pipHandlers, fn)
	b.mu.Unlock()
}

// OnUsageStatsUpdate subscribes to L0 UsageStatsWatcher state snapshots.
func (b *NativeBridge) OnUsageStatsUpdate(fn func(UsageStatsSnapshot)) {
	b.mu.Lock()
	b.usageUpdateHandlers = append(b.usageUpdateHandlers, fn)
	b.mu.Unlock()
}

// OnUsageStatsThreshold subscribes to L0 UsageStatsWatcher continuous-watch threshold hits.
func (b *NativeBridge) OnUsageStatsThreshold(fn func(UsageStatsThresholdEvent)) {
	b.mu.Lock()
	b.usageThreshHandlers = append(b.usageThreshHandlers, fn)
	b.mu.Unlock()
}

// OnScreenSessionEnded subscribes to L1 ScreenProjectionService termination notices.
func (b *NativeBridge) OnScreenSessionEnded(fn func(string)) {
	b.mu.Lock()
	b.screenEndHandlers = append(b.screenEndHandlers, fn)
	b.mu.Unlock()
}

// BringHostToFront asks the Android host to bring MainActivity to the foreground
// (for example when tapping the floating overlay while MainActivity is backgrounded).
func (b *NativeBridge) BringHostToFront() {
	if !b.HasEmbeddedHost() {
		return
	}
	b.callHostVoid("host.bringToFront", nil)
}

// SetOverlayActive notifies AmadeusApp whether a floating overlay is open so
// MainActivity.onDestroy preserves surface 0 routing without killing the overlay.
func (b *NativeBridge) SetOverlayActive(active bool) {
	if !b.HasEmbeddedHost() {
		return
	}
	b.callHostVoid("overlay.state", map[string]any{"active": active})
}

func (b *NativeBridge) deliverIncomingCall(call IncomingCall) {
	now := time.Now()
	key := incomingCallIdempotencyKey(call)
	b.mu.Lock()
	b.pruneAnsweredCallsLocked(now)
	// C11 answered idempotency: once a call has been answered on lock-screen/native UI,
	// suppress both duplicate answered dispatches and stale unanswered rings for the same
	// call so it never re-rings /call or double-navigates.
	if ts, answered := b.answeredCalls[key]; answered && now.Sub(ts) < answeredCallIdempotencyWindow {
		b.mu.Unlock()
		return
	}
	// Defense-in-depth deduplication against dual deep-link + host-event delivery
	// of the same call within a 2-second window.
	if b.lastDeliveredCall != nil && *b.lastDeliveredCall == call && now.Sub(b.lastDeliveredCallAt) < 2*time.Second {
		b.mu.Unlock()
		return
	}
	b.recordDeliveredCallLocked(call, now)
	handlers := append([]func(IncomingCall){}, b.callHandlers...)
	if len(handlers) == 0 {
		cp := call
		b.pendingCall = &cp
	}
	b.mu.Unlock()

	for _, fn := range handlers {
		fn(call)
	}
}

// ConsumePendingCall returns and clears any cold-launch incoming call.
func (b *NativeBridge) ConsumePendingCall() *IncomingCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.pendingCall
	b.pendingCall = nil
	return c
}

// OnIncomingCall subscribes to warm incoming call events and immediately replays any pending call.
func (b *NativeBridge) OnIncomingCall(fn func(IncomingCall)) {
	b.mu.Lock()
	b.callHandlers = append(b.callHandlers, fn)
	pending := b.pendingCall
	b.pendingCall = nil
	b.mu.Unlock()
	if pending != nil {
		fn(*pending)
	}
}

// SyncAlarms pushes the authoritative server alarm list to the Phase 6 Android
// AlarmReceiver (or falls back to NSGo native notifications in standalone builds).
func (b *NativeBridge) SyncAlarms(alarms []NativeAlarm, done func(AlarmCapabilities)) {
	if b.cx == nil || b.cx.Disposed() {
		if done != nil {
			done(AlarmCapabilities{})
		}
		return
	}
	b.cx.Post(func() {
		b.cx.CallHost("alarm.sync", map[string]any{"alarms": alarms}, func(res any, err error) {
			if err != nil {
				if done != nil {
					done(AlarmCapabilities{})
				}
				return
			}
			var caps AlarmCapabilities
			if raw, mErr := json.Marshal(res); mErr == nil {
				_ = json.Unmarshal(raw, &caps)
			}
			if done != nil {
				done(caps)
			}
		})
	})
}

func (b *NativeBridge) AlarmCapabilities(done func(AlarmCapabilities)) {
	if b.cx == nil || b.cx.Disposed() {
		if done != nil {
			done(AlarmCapabilities{})
		}
		return
	}
	b.cx.Post(func() {
		b.cx.CallHost("alarm.capabilities", nil, func(res any, err error) {
			var caps AlarmCapabilities
			if err == nil {
				if raw, mErr := json.Marshal(res); mErr == nil {
					_ = json.Unmarshal(raw, &caps)
				}
			}
			if done != nil {
				done(caps)
			}
		})
	})
}

func (b *NativeBridge) OpenExactAlarmSettings() {
	b.callHostVoid("alarm.openExactSettings", nil)
}

func (b *NativeBridge) OpenFullScreenIntentSettings() {
	b.callHostVoid("alarm.openFullScreenSettings", nil)
}

// ScheduleProactiveCall arms a one-shot Android AlarmManager wake-up for
// "她主动来电" (isolated from user alarms) so lock-screen calls survive Doze
// and process kills on android-host builds.
func (b *NativeBridge) ScheduleProactiveCall(triggerAt time.Time, title, message, source string) {
	if triggerAt.IsZero() {
		b.CancelProactiveCall()
		return
	}
	b.callHostVoid("call.scheduleProactive", map[string]any{
		"triggerAtMs": triggerAt.UnixMilli(),
		"title":       strings.TrimSpace(title),
		"message":     strings.TrimSpace(message),
		"source":      strings.TrimSpace(source),
	})
}

// CancelProactiveCall clears any pending one-shot proactive call alarm on android-host.
func (b *NativeBridge) CancelProactiveCall() {
	b.callHostVoid("call.cancelProactive", nil)
}

// TriggerIncomingCall asks the embedded android-host to immediately present
// IncomingCallActivity via FullScreenIntent notification. Calls done(true) on
// success or done(false) when unavailable or rejected.
func (b *NativeBridge) TriggerIncomingCall(title, message, source, alarmID string, done func(bool)) {
	if !b.HasEmbeddedHost() || b.cx == nil || b.cx.Disposed() {
		if done != nil {
			done(false)
		}
		return
	}
	payload := map[string]any{
		"title":   strings.TrimSpace(title),
		"message": strings.TrimSpace(message),
		"source":  strings.TrimSpace(source),
		"alarmId": strings.TrimSpace(alarmID),
	}
	b.cx.Post(func() {
		b.cx.CallHost("call.triggerIncoming", payload, func(_ any, err error) {
			if done != nil {
				done(err == nil)
			}
		})
	})
}

func (b *NativeBridge) SyncStandbyService(enabled bool) {
	if enabled {
		b.callHostVoid("audioBg.startBackground", nil)
	} else {
		b.callHostVoid("audioBg.stopBackground", nil)
	}
}

func (b *NativeBridge) ActivateBackgroundCapture() {
	b.callHostVoid("audioBg.activateCapture", nil)
}

func (b *NativeBridge) DeactivateBackgroundCapture() {
	b.callHostVoid("audioBg.deactivateCapture", nil)
}

func (b *NativeBridge) GetOemProfile(done func(OemProfile)) {
	fallback := OemProfile{Vendor: "other"}
	if b.cx == nil || b.cx.Disposed() {
		if done != nil {
			done(fallback)
		}
		return
	}
	b.cx.Post(func() {
		b.cx.CallHost("audioBg.getOemProfile", nil, func(res any, err error) {
			if err != nil {
				if done != nil {
					done(fallback)
				}
				return
			}
			prof := fallback
			if raw, mErr := json.Marshal(res); mErr == nil {
				_ = json.Unmarshal(raw, &prof)
			}
			if done != nil {
				done(prof)
			}
		})
	})
}

func (b *NativeBridge) RequestBatteryOptimizationExemption() {
	b.callHostVoid("audioBg.requestBatteryExemption", nil)
}

func (b *NativeBridge) OpenManufacturerBatterySettings() {
	b.callHostVoid("audioBg.openManufacturerBattery", nil)
}

func (b *NativeBridge) OpenBackgroundPopupSettings() {
	b.callHostVoid("audioBg.openPopupSettings", nil)
}

// CallHostJSON invokes a named embedded-host handler and returns the JSON-encoded reply.
func (b *NativeBridge) CallHostJSON(method string, payload any, done func(raw []byte, err error)) {
	b.CallHostJSONTimeout(method, payload, 0, done)
}

// CallHostJSONTimeout invokes a named embedded-host handler with an explicit timeout
// (when timeout <= 0, uses NSGo's default HostCallTimeout).
func (b *NativeBridge) CallHostJSONTimeout(method string, payload any, timeout time.Duration, done func(raw []byte, err error)) {
	if b.cx == nil || b.cx.Disposed() {
		if done != nil {
			done(nil, nil)
		}
		return
	}
	b.cx.Post(func() {
		handleReply := func(res any, err error) {
			if err != nil {
				if done != nil {
					done(nil, err)
				}
				return
			}
			raw, mErr := json.Marshal(res)
			if done != nil {
				done(raw, mErr)
			}
		}
		if timeout > 0 {
			b.cx.CallHostTimeout(method, payload, timeout, handleReply)
		} else {
			b.cx.CallHost(method, payload, handleReply)
		}
	})
}

func (b *NativeBridge) SetKeepAwake(on bool) {
	b.mu.Lock()
	cx := b.cx
	rel := b.keepAwakeRel
	if !on {
		b.keepAwakeRel = nil
	}
	b.mu.Unlock()

	if cx == nil || cx.Disposed() {
		return
	}
	cx.Post(func() {
		if !on {
			if rel != nil {
				rel()
			}
			return
		}
		if rel != nil {
			return
		}
		r := cx.KeepAwake("amadeus-call", core.KeepAwakeOptions{Display: true})
		b.mu.Lock()
		b.keepAwakeRel = r
		b.mu.Unlock()
	})
}

func (b *NativeBridge) PlayHaptic(enabled bool, kind mobile.Haptic) {
	if !enabled || b.cx == nil || b.cx.Disposed() {
		return
	}
	b.cx.Post(func() {
		mobile.PlayHaptic(b.cx, kind)
	})
}

func (b *NativeBridge) OpenURL(u string, done func(bool)) {
	if b.cx == nil || b.cx.Disposed() || strings.TrimSpace(u) == "" {
		if done != nil {
			done(false)
		}
		return
	}
	b.cx.Post(func() {
		b.cx.OpenURL(u, done)
	})
}

func (b *NativeBridge) callHostVoid(method string, payload any) {
	if b.cx == nil || b.cx.Disposed() {
		return
	}
	b.cx.Post(func() {
		b.cx.CallHost(method, payload, func(any, error) {})
	})
}

// SanitizePhoneNumber strips unsafe characters and blocks USSD/MMI codes (* and #)
// before handing a number to tel: (mirrors amadeus-system/src/app/services/mcp/tools/phone.ts).
func SanitizePhoneNumber(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "*#") {
		return "", false
	}
	var b strings.Builder
	for i, r := range s {
		if r == '+' && i == 0 {
			b.WriteRune(r)
			continue
		}
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	digits := strings.TrimPrefix(out, "+")
	if len(digits) < 3 || len(digits) > 20 {
		return "", false
	}
	return out, true
}
