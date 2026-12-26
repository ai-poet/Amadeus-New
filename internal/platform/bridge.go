package platform

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"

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
	Message string `json:"message"`
	Source  string `json:"source"`
	AlarmID string `json:"alarmId"`
}

// AudioBackgroundStatus mirrors amadeus-system/src/app/platform/audioBackground.ts.
type AudioBackgroundStatus struct {
	Running                   bool   `json:"running"`
	BatteryOptimizationExempt bool   `json:"batteryOptimizationExempt"`
	Manufacturer              string `json:"manufacturer"`
}

// OemProfile describes Android vendor-specific battery/autostart guidance pages.
type OemProfile struct {
	Vendor           string `json:"vendor"`
	HasAutostartPage bool   `json:"hasAutostartPage"`
	HasPopupPage     bool   `json:"hasPopupPage"`
}

// NativeBridge unifies Phase 1-5 standalone NSGo services and Phase 6 Android
// embedded Gradle host (NsgoView CallHost / OnHostEvent / openLink) capabilities.
type NativeBridge struct {
	mu           sync.Mutex
	cx           *core.Scope
	pendingCall  *IncomingCall
	callHandlers []func(IncomingCall)
	keepAwakeRel func()
	hostPresent  bool
}

// NewNativeBridge binds to an NSGo scope (cx may be nil in headless unit tests).
func NewNativeBridge(cx *core.Scope) *NativeBridge {
	b := &NativeBridge{cx: cx}
	if cx == nil {
		return b
	}

	// 1. Cold-launch deep link (e.g. amadeus://call?source=alarm&alarmId=1&message=...)
	if opened := mobile.OpenedURL(cx); opened != "" {
		if call, ok := ParseCallLink(opened); ok {
			b.pendingCall = &call
		}
	}

	// 2. Warm-launch deep link (NsgoView.openLink / OS URL scheme)
	mobile.OnOpenLinks(cx, func(links []string) {
		for _, link := range links {
			if call, ok := ParseCallLink(link); ok {
				b.deliverIncomingCall(call)
			}
		}
	})

	// 3. Embedded host event (Phase 6 Android Gradle host NsgoView.send("amadeusIncomingCall", ...))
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

	// Probe whether an embedded native host (Phase 6 android-host) is attached.
	cx.CallHost("amadeus.ping", nil, func(_ any, err error) {
		if err == nil {
			b.mu.Lock()
			b.hostPresent = true
			b.mu.Unlock()
		}
	})

	return b
}

// HasEmbeddedHost reports whether the Phase 6 native Gradle host is attached.
func (b *NativeBridge) HasEmbeddedHost() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hostPresent
}

// ParseCallLink decodes amadeus://call?source=...&alarmId=...&message=...
func ParseCallLink(raw string) (IncomingCall, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "amadeus") {
		return IncomingCall{}, false
	}
	if !strings.EqualFold(u.Host, "call") && !strings.HasPrefix(strings.ToLower(u.Path), "/call") {
		return IncomingCall{}, false
	}
	q := u.Query()
	return IncomingCall{
		Message: q.Get("message"),
		Source:  q.Get("source"),
		AlarmID: q.Get("alarmId"),
	}, true
}

func (b *NativeBridge) deliverIncomingCall(call IncomingCall) {
	b.mu.Lock()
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
