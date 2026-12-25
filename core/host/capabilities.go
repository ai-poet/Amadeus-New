package host

import (
	"runtime"
	"strings"
)

// CapabilitiesSnapshot matches GET /api/system/capabilities response data.
type CapabilitiesSnapshot struct {
	Version      int               `json:"version"`
	Platform     string            `json:"platform"`
	Capabilities CapabilitiesMap   `json:"capabilities"`
	Permissions  map[string]string `json:"permissions"`
}

// CapabilitiesMap groups per-feature status and configuration.
type CapabilitiesMap struct {
	ScreenCapture ScreenCaptureCap `json:"screenCapture"`
	InputControl  InputControlCap  `json:"inputControl"`
	Reminders     RemindersCap     `json:"reminders"`
	Notification  NotificationCap  `json:"notification"`
	MCP           MCPCap           `json:"mcp"`
	Bridge        BridgeCap        `json:"bridge"`
}

type ScreenCaptureCap struct {
	Supported           bool     `json:"supported"`
	Enabled             bool     `json:"enabled"`
	Permission          string   `json:"permission"`
	Modes               []string `json:"modes"`
	FPS                 int      `json:"fps"`
	MaxWidth            int      `json:"maxWidth"`
	JPEGQuality         int      `json:"jpegQuality"`
	AutoIncludeInVision bool     `json:"autoIncludeInVision"`
	Mode                string   `json:"mode,omitempty"`
	Reason              string   `json:"reason,omitempty"`
}

type InputControlCap struct {
	Supported           bool   `json:"supported"`
	Enabled             bool   `json:"enabled"`
	Permission          string `json:"permission"`
	Hotkey              string `json:"hotkey"`
	HotkeyState         string `json:"hotkeyState"`
	Reason              string `json:"reason,omitempty"`
	MaxActionsPerMinute int    `json:"maxActionsPerMinute"`
	Scope               string `json:"scope"`
	ConfirmDangerous    bool   `json:"confirmDangerous"`
}

type RemindersCap struct {
	Supported   bool   `json:"supported"`
	Enabled     bool   `json:"enabled"`
	Sound       bool   `json:"sound"`
	Count       int    `json:"count"`
	NextAt      string `json:"nextAt,omitempty"`
	Permission  string `json:"permission"`
	TrayVisible bool   `json:"trayVisible"`
}

type NotificationCap struct {
	Permission string `json:"permission"`
}

type MCPCap struct {
	Enabled         bool   `json:"enabled"`
	Initialized     bool   `json:"initialized"`
	Tools           int    `json:"tools"`
	ServerName      string `json:"serverName"`
	ServerVersion   string `json:"serverVersion"`
	ProtocolVersion string `json:"protocolVersion"`
	LastError       string `json:"lastError"`
}

type BridgeCap struct {
	Version     int      `json:"version"`
	Ops         []string `json:"ops"`
	TrayVisible bool     `json:"trayVisible"`
}

// PlatformName maps runtime.GOOS values to the frontend capability platform string.
func PlatformName(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin", "macos":
		return "macos"
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	default:
		return "web"
	}
}

// CurrentPlatform returns the normalized platform name for the current binary.
func CurrentPlatform() string {
	return PlatformName(runtime.GOOS)
}

// SupportedBridgeOps returns the P3-P0 bridge operations handled by Bridge.
func SupportedBridgeOps() []string {
	return []string{
		"clipboard.read",
		"clipboard.write",
		"keepAwake",
		"notification.permission",
		"notification.request",
		"notify",
		"openUrl",
		"permission.openSettings",
		"permission.request",
		"permission.status",
		"system.capabilities",
	}
}
