package config

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// ScreenCaptureConfig controls screen capture settings (delivery in P3-P1).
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

// FunConfig controls playful companion features (time-aware desktop pet bubbles
// and persona-voiced reminder notifications).
type FunConfig struct {
	PetBubbles  PetBubblesConfig  `json:"petBubbles,omitempty"`
	NotifyVoice NotifyVoiceConfig `json:"notifyVoice,omitempty"`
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
			Enabled:             true,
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
		},
	}
}

// UnmarshalJSON decodes systemCapabilities on top of the defaults, so a
// partially written block (e.g. only {"reminders":{"sound":false}}) keeps the
// defaults for every field it omits — including booleans, which would
// otherwise silently become false (mcp.enabled/reminders.enabled/screenCapture.
// enabled/inputControl.confirmDangerous). Explicitly written values win.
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

	return sc
}
