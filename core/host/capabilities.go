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
	Pet           *PetCap          `json:"pet,omitempty"`
	Widget        *WidgetCap       `json:"widget,omitempty"`
	Pip           *PipCap          `json:"pip,omitempty"`
	HotKeys       []HotKeyCap      `json:"hotkeys,omitempty"`
	Fun           *FunCap          `json:"fun,omitempty"`
}

// FunCap exposes playful companion settings and live scheduler state.
type FunCap struct {
	PetBubbles  PetBubblesCap  `json:"petBubbles"`
	NotifyVoice NotifyVoiceCap `json:"notifyVoice"`
	PetGestures PetGesturesCap `json:"petGestures"`
	CallMe      CallMeCap      `json:"callMe"`
	ScreenAware ScreenAwareCap `json:"screenAware"`
	PetTouch    PetTouchCap    `json:"petTouch"`
	VideoWatch  *VideoWatchCap `json:"videoWatch,omitempty"`
}

// VideoWatchCap reports Android L0 short-video watching duration awareness
// configuration and live stats (UsageStats only; no screenshots or content).
type VideoWatchCap struct {
	Enabled           bool             `json:"enabled"`
	Supported         bool             `json:"supported"`
	Permission        string           `json:"permission,omitempty"` // "granted" | "denied" | "unavailable"
	Running           bool             `json:"running,omitempty"`
	Thresholds        []int            `json:"thresholds,omitempty"`
	Packages          []string         `json:"packages,omitempty"`
	CurrentPackage    string           `json:"currentPackage,omitempty"`
	CurrentAppName    string           `json:"currentAppName,omitempty"`
	IsVideoApp        bool             `json:"isVideoApp,omitempty"`
	ContinuousSeconds int64            `json:"continuousSeconds,omitempty"`
	TodayVideoSeconds int64            `json:"todayVideoSeconds,omitempty"`
	TodayPerApp       map[string]int64 `json:"todayPerApp,omitempty"`
	LastAlertText     string           `json:"lastAlertText,omitempty"`
	LastAlertAt       string           `json:"lastAlertAt,omitempty"`
}

// PetTouchCap reports whether camera hand-to-pet tracking (摄像头摸立绘) is enabled.
type PetTouchCap struct {
	Enabled bool `json:"enabled"`
}

// PetGesturesCap reports whether the desktop pet's right-click gestures
// (「摸摸她」/「戳一下」) are available.
type PetGesturesCap struct {
	Enabled bool `json:"enabled"`
}

// CallMeCap reports her proactive incoming-call schedule settings and state.
type CallMeCap struct {
	Enabled     bool   `json:"enabled"`
	WakingHours string `json:"wakingHours"`
	MaxPerDay   int    `json:"maxPerDay"`
	MinGapHours int    `json:"minGapHours"`
	NextAt      string `json:"nextAt,omitempty"`
	LastFired   string `json:"lastFired,omitempty"`
	FiredToday  int    `json:"firedToday,omitempty"`
}

// ScreenAwareCap reports the lightweight screen awareness switch. The
// privacy copy lives in the settings page: only the app name, whether it is
// full screen and the idle seconds are read; no screenshots and no window
// titles.
type ScreenAwareCap struct {
	Enabled bool `json:"enabled"`
	// LaunchEnabled mirrors the -screen-aware / AMADEUS_SCREEN_AWARE=1 switch:
	// reading needs both the config switch and the launch switch. It is
	// always serialized (no omitempty) so the settings page can tell "started
	// without the launch switch" from a missing field and show the hint.
	LaunchEnabled bool `json:"launchEnabled"`
}

// PetBubblesCap reports time-aware desktop pet bubble configuration and status.
type PetBubblesCap struct {
	Enabled            bool              `json:"enabled"`
	QuietHours         string            `json:"quietHours"`
	MaxPerDay          int               `json:"maxPerDay"`
	IntervalMinMinutes int               `json:"intervalMinMinutes"`
	IntervalMaxMinutes int               `json:"intervalMaxMinutes"`
	NextAt             string            `json:"nextAt,omitempty"`
	LastFired          map[string]string `json:"lastFired,omitempty"`
	FiredToday         int               `json:"firedToday,omitempty"`
}

// NotifyVoiceCap reports whether Kurisu-voiced reminder notifications are on.
type NotifyVoiceCap struct {
	Enabled bool `json:"enabled"`
}

// PetControlAction* constants enumerate the supported actions for the
// "pet.control" bridge op (PetControlRequest.Action):
//   - "status" / "show" / "hide" / "toggle" / "update": query or mutate desktop pet window prefs.
//   - "toggleChat": flip (or pin via ChatOpen) between sprite and RINE chat states.
//   - "bubble": display a transient local Kurisu bubble on the desktop pet via
//     PetControlRequest.{Text, Emotion, DurationMs} (backed by showLocalBubbleWithEmotion).
const (
	PetControlActionStatus     = "status"
	PetControlActionShow       = "show"
	PetControlActionHide       = "hide"
	PetControlActionToggle     = "toggle"
	PetControlActionUpdate     = "update"
	PetControlActionToggleChat = "toggleChat"
	PetControlActionBubble     = "bubble"
)

// PetCap describes desktop transparent pet support and state.
// Frontend controls the pet via bridge op "pet.control" (PetControlRequest),
// supporting window actions (status/show/hide/toggle/update/toggleChat) and
// transient local bubbles (action:"bubble" with text/emotion/durationMs).
type PetCap struct {
	Supported          bool   `json:"supported"`
	Visible            bool   `json:"visible"`
	AlwaysOnTop        bool   `json:"alwaysOnTop"`
	AllWorkspaces      bool   `json:"allWorkspaces"`
	ClickThroughLocked bool   `json:"clickThroughLocked"`
	Mode               string `json:"mode,omitempty"`       // "desktop" | "overlay"
	Style              string `json:"style,omitempty"`      // "frameless" | "phone" (mobile overlay)
	Muted              bool   `json:"muted,omitempty"`      // mobile overlay bubble mute
	Permission         string `json:"permission,omitempty"` // "granted" | "denied" | "unavailable"
	Reason             string `json:"reason,omitempty"`
}

// WidgetCap describes Home Screen App Widget availability and pinning support.
type WidgetCap struct {
	Available     bool   `json:"available"`
	CanPin        bool   `json:"canPin"`
	CanPinStatus  string `json:"canPinStatus,omitempty"` // "supported" | "unsupported" | "unknown"
	Kind          string `json:"kind,omitempty"`
	LastUpdatedAt string `json:"lastUpdatedAt,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// PipCap describes Android realtime-call Picture-in-Picture capability.
type PipCap struct {
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	InCall    bool   `json:"inCall"`
	Active    bool   `json:"active"`
	Status    string `json:"status,omitempty"` // "ready" | "unknown"
}

// HotKeyCap reports a registered desktop global shortcut and its OS state.
type HotKeyCap struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Combination string `json:"combination"`
	Enabled     bool   `json:"enabled"`
	State       string `json:"state"` // "registered" | "taken" | "pending" | "unsupported" | "disabled"
	// SharedCombination is true when the platform still fires Combination but
	// another app registered it first (Windows/X11), so the key press reaches
	// both apps. State stays "registered" in that case.
	SharedCombination bool `json:"sharedCombination,omitempty"`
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
	ReceiptScope string   `json:"receiptScope,omitempty"`
	Epoch        string   `json:"epoch,omitempty"`
	WindowID     string   `json:"windowId,omitempty"`
	RuntimeID    string   `json:"runtimeId,omitempty"`
	V2Ops        []string `json:"v2Ops,omitempty"`
	Version      int      `json:"version"`
	Ops          []string `json:"ops"`
	TrayVisible  bool     `json:"trayVisible"`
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
	case "ios":
		return "ios"
	case "android":
		return "android"
	default:
		return "web"
	}
}

// CurrentPlatform returns the normalized platform name for the current binary.
func CurrentPlatform() string {
	return PlatformName(runtime.GOOS)
}

// SupportedBridgeOps returns the bridge operations supported by Bridge.
func SupportedBridgeOps() []string {
	return []string{
		"ability.list", "ability.prepare", "ability.resolve", "ability.resume", "ability.cancel", "ability.setPolicy", "permission.probeMany", "device.summary", "videoWatch.lease",
		"alarm.capabilities",
		"alarm.openExactSettings",
		"alarm.openFullScreenSettings",
		"alarm.sync",
		"app.exit",
		"appUpdate.canInstall",
		"appUpdate.check",
		"appUpdate.downloadAndInstall",
		"appUpdate.install",
		"appUpdate.openInstallSettings",
		"appUpdate.setAuto",
		"appUpdate.setChannel",
		"appUpdate.status",
		"audioBg.activateCapture",
		"audioBg.deactivateCapture",
		"audioBg.getOemProfile",
		"audioBg.getStatus",
		"audioBg.isBatteryOptimizationExempt",
		"audioBg.openBackgroundPopupSettings",
		"audioBg.openManufacturerBatterySettings",
		"audioBg.requestBatteryOptimizationExemption",
		"audioBg.startBackground",
		"audioBg.stopBackground",
		"audioBg.wasServiceKilled",
		"bridge.ready", "media.acquire", "media.release", "media.check", "quote.sync",
		"call.consumePending",
		"camera.takePhoto",
		"clipboard.read",
		"clipboard.write",
		"device.status",
		"file.pickFiles",
		"file.pickImages",
		"haptics",
		"hotkeys.update",
		"keepAwake",
		"keyboard.hide",
		"location.current",
		"notification.permission",
		"notification.request",
		"notify",
		"openUrl",
		"overlay.openSettings",
		"overlay.permission",
		"overlay.requestPermission",
		"permission.openSettings",
		"permission.request",
		"permission.status",
		"pet.control",
		"pet.hand",
		"pip.setState",
		"pip.status",
		"screen.consumePendingLook",
		"screen.lookAck",
		"screen.lookOnce",
		"screen.mobileStatus",
		"screen.setSessionPrefs",
		"screen.stopSession",
		"stage.syncState",
		"statusBar.set",
		"system.capabilities",
		"videoWatch.blacklist",
		"videoWatch.openUsageSettings",
		"videoWatch.status",
		"widget.pin",
		"widget.refresh",
		"widget.status",
	}
}
