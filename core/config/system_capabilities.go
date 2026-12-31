package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SystemCapabilities configures desktop/system-level features and the built-in
// client MCP server.
type SystemCapabilities struct {
	ScreenCapture ScreenCaptureConfig `json:"screenCapture,omitempty"`
	InputControl  InputControlConfig  `json:"inputControl,omitempty"`
	Reminders     RemindersConfig     `json:"reminders,omitempty"`
	MCP           MCPConfig           `json:"mcp,omitempty"`
	Fun           FunConfig           `json:"fun,omitempty"`
}

// ScreenCaptureConfig controls one-shot read-only screen capture (E4 / M1).
// Off by default for privacy: only captures on explicit trigger, never records
// continuously or uploads automatically.
type ScreenCaptureConfig struct {
	Enabled             bool   `json:"enabled"`
	FPS                 int    `json:"fps,omitempty"`
	MaxWidth            int    `json:"maxWidth,omitempty"`
	JPEGQuality         int    `json:"jpegQuality,omitempty"`
	AutoIncludeInVision bool   `json:"autoIncludeInVision,omitempty"`
	Mode                string `json:"mode,omitempty"` // "stream" | "pick" (default "pick")
}

// InputControlConfig controls desktop input injection settings (delivery in P3-P2).
type InputControlConfig struct {
	Enabled             bool   `json:"enabled"`
	Hotkey              string `json:"hotkey,omitempty"`
	ConfirmDangerous    bool   `json:"confirmDangerous"`
	MaxActionsPerMinute int    `json:"maxActionsPerMinute,omitempty"`
	Scope               string `json:"scope,omitempty"` // "fullscreen" | "window" (default "fullscreen")
}

// RemindersConfig controls local reminder scheduling and notifications.
type RemindersConfig struct {
	Enabled      bool   `json:"enabled"`
	Sound        bool   `json:"sound"`
	PersistTo    string `json:"persistTo,omitempty"`
	MissedPolicy string `json:"missedPolicy,omitempty"` // "fireOnce" | "skip" (default "fireOnce")
}

// MCPConfig controls the built-in client MCP server.
type MCPConfig struct {
	Enabled         bool   `json:"enabled"`
	ServerName      string `json:"serverName,omitempty"`
	ServerVersion   string `json:"serverVersion,omitempty"`
	ProtocolVersion string `json:"protocolVersion,omitempty"`
}

// FunConfig controls playful companion features (time-aware desktop pet bubbles,
// persona-voiced reminder notifications, pet gestures, her incoming call,
// lightweight screen awareness, camera hand-to-pet touch, and Android L0
// short-video watching duration awareness).
type FunConfig struct {
	PetBubbles  PetBubblesConfig  `json:"petBubbles,omitempty"`
	NotifyVoice NotifyVoiceConfig `json:"notifyVoice,omitempty"`
	PetGestures PetGesturesConfig `json:"petGestures,omitempty"` // 2-3 桌宠手势
	CallMe      CallMeConfig      `json:"callMe,omitempty"`      // 2-1 她主动来电
	ScreenAware ScreenAwareConfig `json:"screenAware,omitempty"` // 2-2 看屏轻量版
	PetTouch    PetTouchConfig    `json:"petTouch,omitempty"`    // E2 摄像头摸立绘
	VideoWatch  VideoWatchConfig  `json:"videoWatch,omitempty"`  // M2 L0 刷短视频时长感知
}

// VideoWatchConfig controls Android L0 short-video watching reminders
// (UsageStats package name & dwell duration only; no screenshots or content).
// Enabled defaults to true, and only activates after the user explicitly grants
// Usage Access permission (PACKAGE_USAGE_STATS).
type VideoWatchConfig struct {
	Enabled    bool     `json:"enabled"`
	Thresholds []int    `json:"thresholds,omitempty"` // continuous minutes, default [5, 15, 30]
	Packages   []string `json:"packages,omitempty"`   // optional custom list; empty uses built-in short-video list
}

// PetTouchConfig controls E2 camera hand-to-pet tracking (摄像头摸立绘).
// Off by default for privacy: camera frames stay local in memory, never saved
// or uploaded.
type PetTouchConfig struct {
	Enabled bool `json:"enabled"`
}

// PetGesturesConfig controls the desktop pet's right-click gestures
// (「摸摸她」/「戳一下」).
type PetGesturesConfig struct {
	Enabled bool `json:"enabled"`
}

// CallMeConfig controls her proactive "call me" (she reaches out with a system
// notification at a random moment inside WakingHours every day). Disruptive by
// nature, so it is off by default.
type CallMeConfig struct {
	Enabled     bool   `json:"enabled"`
	WakingHours string `json:"wakingHours,omitempty"` // "HH:MM-HH:MM", default "10:00-21:00"
	MaxPerDay   int    `json:"maxPerDay,omitempty"`   // default 1
	MinGapHours int    `json:"minGapHours,omitempty"` // default 6
}

// ScreenAwareConfig controls the lightweight screen awareness (frontmost app
// name + full-screen flag + idle seconds; no screenshots, no window titles).
// Off by default; even when on it also needs the -screen-aware launch switch /
// AMADEUS_SCREEN_AWARE=1.
type ScreenAwareConfig struct {
	Enabled bool `json:"enabled"`
}

// PetBubblesConfig controls proactive desktop pet bubbles.
type PetBubblesConfig struct {
	Enabled            bool   `json:"enabled"`
	QuietHours         string `json:"quietHours,omitempty"`         // "HH:MM-HH:MM", default "00:00-07:00"
	MaxPerDay          int    `json:"maxPerDay,omitempty"`          // default 6
	IntervalMinMinutes int    `json:"intervalMinMinutes,omitempty"` // default 120
	IntervalMaxMinutes int    `json:"intervalMaxMinutes,omitempty"` // default 240
}

// NotifyVoiceConfig controls Kurisu-voiced notification templates.
type NotifyVoiceConfig struct {
	Enabled bool `json:"enabled"`
}

// ParseQuietHours parses "HH:MM-HH:MM" into minute-of-day bounds [0, 1439].
// Equal start and end (e.g. "00:00-00:00") is valid and disables quiet hours.
func ParseQuietHours(raw string) (startMin, endMin int, ok bool) {
	left, right, found := strings.Cut(strings.TrimSpace(raw), "-")
	if !found {
		return 0, 0, false
	}
	sm, ok1 := parseHHMM(left)
	em, ok2 := parseHHMM(right)
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return sm, em, true
}

func parseHHMM(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	hhStr, mmStr, ok := strings.Cut(s, ":")
	if !ok || len(hhStr) != 2 || len(mmStr) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(hhStr)
	m, err2 := strconv.Atoi(mmStr)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// DefaultSystemCapabilities returns the default configuration used when
// "systemCapabilities" is omitted from config.json.
func DefaultSystemCapabilities() SystemCapabilities {
	return SystemCapabilities{
		ScreenCapture: ScreenCaptureConfig{
			Enabled:             true, // available on demand, never a capture lease
			FPS:                 2,
			MaxWidth:            1280,
			JPEGQuality:         70,
			AutoIncludeInVision: false,
			Mode:                "pick",
		},
		InputControl: InputControlConfig{
			Enabled:             false,
			Hotkey:              "mod+shift+Escape",
			ConfirmDangerous:    true,
			MaxActionsPerMinute: 30,
			Scope:               "fullscreen",
		},
		Reminders: RemindersConfig{
			Enabled:      true,
			Sound:        true,
			PersistTo:    "~/.amadeus/reminders.json",
			MissedPolicy: "fireOnce",
		},
		MCP: MCPConfig{
			Enabled:         true,
			ServerName:      "amadeus-nsgo",
			ServerVersion:   "1.0.0",
			ProtocolVersion: "2025-06-18",
		},
		Fun: FunConfig{
			PetBubbles: PetBubblesConfig{
				Enabled:            true,
				QuietHours:         "00:00-07:00",
				MaxPerDay:          6,
				IntervalMinMinutes: 120,
				IntervalMaxMinutes: 240,
			},
			NotifyVoice: NotifyVoiceConfig{
				Enabled: true,
			},
			PetGestures: PetGesturesConfig{
				Enabled: true,
			},
			CallMe: CallMeConfig{
				Enabled:     false,
				WakingHours: "10:00-21:00",
				MaxPerDay:   1,
				MinGapHours: 6,
			},
			ScreenAware: ScreenAwareConfig{
				Enabled: false,
			},
			PetTouch: PetTouchConfig{
				Enabled: false, // camera hand tracking requires an explicit task
			},
			VideoWatch: VideoWatchConfig{
				Enabled:    true,
				Thresholds: []int{5, 15, 30},
			},
		},
	}
}

// UnmarshalJSON decodes systemCapabilities on top of the defaults, so a
// partially written block (e.g. only {"reminders":{"sound":false}}) keeps the
// defaults for every field it omits — including booleans, which would
// otherwise silently become false (mcp.enabled/reminders.enabled/
// inputControl.confirmDangerous). Explicitly written values win.
//
// Decoding stays strict like the outer config decoder (DisallowUnknownFields):
// a misspelled nested key (e.g. "mcp":{"enabld":false}) is an error instead of
// being silently ignored while the default value takes effect.
func (sc *SystemCapabilities) UnmarshalJSON(data []byte) error {
	type rawCaps SystemCapabilities
	merged := rawCaps(DefaultSystemCapabilities())
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&merged); err != nil {
		return err
	}
	*sc = SystemCapabilities(merged)
	return nil
}

// Normalized fills zero or invalid non-boolean fields with defaults while
// preserving explicit boolean settings. It is idempotent; missing booleans in a
// decoded config file are already restored by UnmarshalJSON.
func (sc SystemCapabilities) Normalized() SystemCapabilities {
	def := DefaultSystemCapabilities()

	if sc.ScreenCapture.FPS <= 0 {
		sc.ScreenCapture.FPS = def.ScreenCapture.FPS
	}
	if sc.ScreenCapture.MaxWidth <= 0 {
		sc.ScreenCapture.MaxWidth = def.ScreenCapture.MaxWidth
	}
	if sc.ScreenCapture.JPEGQuality <= 0 || sc.ScreenCapture.JPEGQuality > 100 {
		sc.ScreenCapture.JPEGQuality = def.ScreenCapture.JPEGQuality
	}
	switch strings.TrimSpace(sc.ScreenCapture.Mode) {
	case "stream", "pick":
		sc.ScreenCapture.Mode = strings.TrimSpace(sc.ScreenCapture.Mode)
	default:
		sc.ScreenCapture.Mode = def.ScreenCapture.Mode
	}

	if strings.TrimSpace(sc.InputControl.Hotkey) == "" {
		sc.InputControl.Hotkey = def.InputControl.Hotkey
	} else {
		sc.InputControl.Hotkey = strings.TrimSpace(sc.InputControl.Hotkey)
	}
	if sc.InputControl.MaxActionsPerMinute <= 0 {
		sc.InputControl.MaxActionsPerMinute = def.InputControl.MaxActionsPerMinute
	}
	switch strings.TrimSpace(sc.InputControl.Scope) {
	case "fullscreen", "window":
		sc.InputControl.Scope = strings.TrimSpace(sc.InputControl.Scope)
	default:
		sc.InputControl.Scope = def.InputControl.Scope
	}

	if strings.TrimSpace(sc.Reminders.PersistTo) == "" {
		sc.Reminders.PersistTo = def.Reminders.PersistTo
	} else {
		sc.Reminders.PersistTo = strings.TrimSpace(sc.Reminders.PersistTo)
	}
	switch strings.TrimSpace(sc.Reminders.MissedPolicy) {
	case "fireOnce", "skip":
		sc.Reminders.MissedPolicy = strings.TrimSpace(sc.Reminders.MissedPolicy)
	default:
		sc.Reminders.MissedPolicy = def.Reminders.MissedPolicy
	}

	if strings.TrimSpace(sc.MCP.ServerName) == "" {
		sc.MCP.ServerName = def.MCP.ServerName
	} else {
		sc.MCP.ServerName = strings.TrimSpace(sc.MCP.ServerName)
	}
	if strings.TrimSpace(sc.MCP.ServerVersion) == "" {
		sc.MCP.ServerVersion = def.MCP.ServerVersion
	} else {
		sc.MCP.ServerVersion = strings.TrimSpace(sc.MCP.ServerVersion)
	}
	if strings.TrimSpace(sc.MCP.ProtocolVersion) == "" {
		sc.MCP.ProtocolVersion = def.MCP.ProtocolVersion
	} else {
		sc.MCP.ProtocolVersion = strings.TrimSpace(sc.MCP.ProtocolVersion)
	}

	if sm, em, ok := ParseQuietHours(sc.Fun.PetBubbles.QuietHours); !ok {
		sc.Fun.PetBubbles.QuietHours = def.Fun.PetBubbles.QuietHours
	} else {
		sc.Fun.PetBubbles.QuietHours = fmt.Sprintf("%02d:%02d-%02d:%02d", sm/60, sm%60, em/60, em%60)
	}
	if sc.Fun.PetBubbles.MaxPerDay <= 0 {
		sc.Fun.PetBubbles.MaxPerDay = def.Fun.PetBubbles.MaxPerDay
	}
	if sc.Fun.PetBubbles.IntervalMinMinutes <= 0 {
		sc.Fun.PetBubbles.IntervalMinMinutes = def.Fun.PetBubbles.IntervalMinMinutes
	}
	if sc.Fun.PetBubbles.IntervalMaxMinutes <= 0 {
		sc.Fun.PetBubbles.IntervalMaxMinutes = def.Fun.PetBubbles.IntervalMaxMinutes
	}
	if sc.Fun.PetBubbles.IntervalMaxMinutes < sc.Fun.PetBubbles.IntervalMinMinutes {
		sc.Fun.PetBubbles.IntervalMaxMinutes = sc.Fun.PetBubbles.IntervalMinMinutes
	}

	// 2-1 她主动来电：可打扰时段默认 10:00–21:00；prompt() 写入的旧配置里
	// 可能没有 callMe 字段（零值），这里把零/非法值补回默认，显式写 0 的
	// 上限/间隔也回落到默认（1 次 / 6 小时）。
	// WakingHours must be a non-empty window: start == end (e.g. "10:00-10:00")
	// is not a window and falls back to the default like a malformed value.
	// start > end is a cross-midnight window (e.g. "23:00-02:00": callable up
	// to 23:59 and again from 02:00, 00:00–01:59 being the bubble-day gap).
	if sm, em, ok := ParseQuietHours(sc.Fun.CallMe.WakingHours); !ok || sm == em {
		sc.Fun.CallMe.WakingHours = def.Fun.CallMe.WakingHours
	} else {
		sc.Fun.CallMe.WakingHours = fmt.Sprintf("%02d:%02d-%02d:%02d", sm/60, sm%60, em/60, em%60)
	}
	if sc.Fun.CallMe.MaxPerDay <= 0 {
		sc.Fun.CallMe.MaxPerDay = def.Fun.CallMe.MaxPerDay
	}
	if sc.Fun.CallMe.MinGapHours <= 0 {
		sc.Fun.CallMe.MinGapHours = def.Fun.CallMe.MinGapHours
	}

	sc.Fun.VideoWatch.Thresholds = NormalizeVideoWatchThresholds(sc.Fun.VideoWatch.Thresholds)
	sc.Fun.VideoWatch.Packages = NormalizeVideoWatchPackages(sc.Fun.VideoWatch.Packages)

	return sc
}

// NormalizeVideoWatchThresholds deduplicates, clamps to [1, 240], and sorts
// continuous-watching minute thresholds, falling back to [5, 15, 30] when empty.
func NormalizeVideoWatchThresholds(in []int) []int {
	if len(in) == 0 {
		return []int{5, 15, 30}
	}
	seen := make(map[int]struct{}, len(in))
	out := make([]int, 0, len(in))
	for _, v := range in {
		if v < 1 || v > 240 {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
		if len(out) >= 8 {
			break
		}
	}
	if len(out) == 0 {
		return []int{5, 15, 30}
	}
	slices.Sort(out)
	return out
}

// NormalizeVideoWatchPackages trims, lowercases, and deduplicates Android package names.
func NormalizeVideoWatchPackages(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
		if len(out) >= 50 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
