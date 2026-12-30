package host

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

// NotifyRequest is the full notification payload a Backend delivers, including
// the sound options a reminder chooses (Silent/SoundName). A zero SoundName with
// Silent=false asks for the platform default sound.
type NotifyRequest struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Silent    bool   `json:"silent"`
	SoundName string `json:"soundName,omitempty"`
}

// Backend is implemented by the NSGo ScopeHost (or a fake in unit tests).
type Backend interface {
	Notify(req NotifyRequest) (bool, error)
	NotificationPermission() (string, error)
	RequestNotificationPermission() (string, error)
	PermissionStatus(name string) (string, error)
	RequestPermission(name string) (string, error)
	OpenPermissionSettings(name string) (bool, error)
	OpenURL(url string) (bool, error)
	ClipboardRead() (string, error)
	ClipboardWrite(text string) error
	KeepAwake(on bool) error
	Capabilities() CapabilitiesSnapshot
}

// DeviceStatus describes live host hardware/OS status for self.get_device_status
// and frontend device/network helpers.
type DeviceStatus struct {
	Platform   string   `json:"platform"`
	Model      string   `json:"model,omitempty"`
	DeviceName string   `json:"deviceName,omitempty"`
	OSVersion  string   `json:"osVersion,omitempty"`
	Battery    *int     `json:"battery"`
	Charging   *bool    `json:"charging"`
	Connected  bool     `json:"connected"`
	Network    string   `json:"network"`
	Foreground bool     `json:"foreground"`
	Metered    bool     `json:"metered,omitempty"`
	SafeArea   *EdgesPx `json:"safeArea,omitempty"`
	// Screen is the 2-2 lightweight screen awareness reading (frontmost app
	// name + full-screen flag + idle seconds). Nil unless fun.screenAware is
	// enabled AND the app was started with -screen-aware / AMADEUS_SCREEN_AWARE=1;
	// while nil no frontmost/idle API was called.
	Screen *ForegroundStatus `json:"screen,omitempty"`
}

// ForegroundStatus is one on-demand reading for the lightweight screen
// awareness (2-2 看屏轻量版「你在干嘛」): the frontmost application's name and
// id, whether it is full screen, and how long the user has been idle.
// Privacy: only these fields are read — no screenshots, no window titles,
// no upload; the value is only returned to the local MCP tool / device.status.
type ForegroundStatus struct {
	Available   bool     `json:"available"`
	Reason      string   `json:"reason,omitempty"`
	AppName     string   `json:"appName,omitempty"`
	AppID       string   `json:"appId,omitempty"`
	FullScreen  bool     `json:"fullScreen"`
	IdleSeconds *float64 `json:"idleSeconds,omitempty"`
	ReadAt      string   `json:"readAt,omitempty"`
}

// EdgesPx reports safe area inset values in logical points/pixels.
type EdgesPx struct {
	Top    float32 `json:"top"`
	Right  float32 `json:"right"`
	Bottom float32 `json:"bottom"`
	Left   float32 `json:"left"`
}

// LocationResult is a one-shot geographic position from the host OS.
type LocationResult struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Accuracy  float64 `json:"accuracy"`
}

// DeviceBackend is an optional Backend extension exposing device status,
// status bar control, haptics, keyboard dismissal, exit, and geolocation.
type DeviceBackend interface {
	DeviceStatus() (DeviceStatus, error)
	SetStatusBar(mode string, immersive *bool) error
	PlayHaptic(style string) error
	HideKeyboard() error
	ExitApp() error
	Locate() (LocationResult, error)
}

// PickImagesRequest configures native photo selection.
type PickImagesRequest struct {
	Multiple     bool    `json:"multiple"`
	Limit        int     `json:"limit"`
	MaxDimension int     `json:"maxDimension"`
	Quality      float32 `json:"quality"`
}

// PickFilesRequest configures native file selection.
type PickFilesRequest struct {
	Multiple bool     `json:"multiple"`
	Limit    int      `json:"limit"`
	Types    []string `json:"types"`
	Title    string   `json:"title"`
}

// TakePhotoRequest configures native camera capture.
type TakePhotoRequest struct {
	MaxDimension int     `json:"maxDimension"`
	Quality      float32 `json:"quality"`
}

// PickedFileInfo describes a host-picked image/file served over the local
// /api/system/picked/<id> streaming endpoint.
type PickedFileInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	MIME string `json:"mime"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

// MediaPickerBackend is an optional Backend extension providing native file,
// photo picker, and camera capture (working around WebView <input type="file"> gaps).
type MediaPickerBackend interface {
	PickImages(req PickImagesRequest) ([]PickedFileInfo, error)
	PickFiles(req PickFilesRequest) ([]PickedFileInfo, error)
	TakePhoto(req TakePhotoRequest) (*PickedFileInfo, error)
}

// AppUpdateProgress reports native APK download progress to the page.
type AppUpdateProgress struct {
	Percent int   `json:"percent"`
	Bytes   int64 `json:"bytes"`
	Total   int64 `json:"total"`
}

// AppUpdateBackend is an optional Backend extension for Android APK installation.
type AppUpdateBackend interface {
	CanInstallPackages() (bool, error)
	OpenInstallSettings() (bool, error)
	DownloadAndInstallAPK(downloadURL, md5Hex string, onProgress func(AppUpdateProgress)) error
}

// AppUpdateRelease describes one release entry reported by NSGo's native updater.
type AppUpdateRelease struct {
	Version   string `json:"version"`
	Build     string `json:"build,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Published string `json:"published,omitempty"`
	Page      string `json:"page,omitempty"`
	Notes     string `json:"notes,omitempty"`
	Language  string `json:"language,omitempty"`
	NotesSize int64  `json:"notesSize,omitempty"`
}

// AppUpdateOrigin describes where an installed desktop copy came from.
type AppUpdateOrigin struct {
	Kind     string `json:"kind"` // "unknown" | "appimage" | "binary" | "package" | "portable" | "bundle"
	Manager  string `json:"manager,omitempty"`
	Package  string `json:"package,omitempty"`
	Direct   bool   `json:"direct,omitempty"`
	Writable bool   `json:"writable,omitempty"`
}

// AppUpdateStatus mirrors NSGo's updater.Status snapshot for frontend display.
type AppUpdateStatus struct {
	Supported          bool               `json:"supported"`
	Managed            string             `json:"managed"` // "unavailable" | "self" | "page" | "development" | "channel" | "store"
	Store              string             `json:"store,omitempty"`
	Channels           bool               `json:"channels"`
	Channel            string             `json:"channel,omitempty"`
	AutomaticChecks    bool               `json:"automaticChecks"`
	AutomaticDownloads bool               `json:"automaticDownloads"`
	Phase              string             `json:"phase"` // "idle" | "downloading" | "installing" | "ready"
	Loaded             int64              `json:"loaded"`
	Total              int64              `json:"total"`
	Percent            int                `json:"percent"`
	LastCheck          string             `json:"lastCheck,omitempty"`
	CurrentVersion     string             `json:"currentVersion,omitempty"`
	CurrentBuild       string             `json:"currentBuild,omitempty"`
	Available          *AppUpdateRelease  `json:"available,omitempty"`
	Releases           []AppUpdateRelease `json:"releases,omitempty"`
	Origin             *AppUpdateOrigin   `json:"origin,omitempty"`
}

// AppUpdateCheckRequest configures an appUpdate.check call.
type AppUpdateCheckRequest struct {
	Background bool `json:"background,omitempty"`
}

// AppUpdateCheckResult reports the outcome of NSGo updater.Find + release notes loading.
type AppUpdateCheckResult struct {
	Found      bool               `json:"found"`
	App        string             `json:"app,omitempty"`
	Current    string             `json:"current,omitempty"`
	Version    string             `json:"version,omitempty"`
	Build      string             `json:"build,omitempty"`
	Channel    string             `json:"channel,omitempty"`
	Published  string             `json:"published,omitempty"`
	Page       string             `json:"page,omitempty"`
	Notes      string             `json:"notes,omitempty"`
	Size       int64              `json:"size,omitempty"`
	CanInstall bool               `json:"canInstall"`
	Restart    bool               `json:"restart,omitempty"`
	Shown      bool               `json:"shown,omitempty"`
	Managed    string             `json:"managed"`
	Store      string             `json:"store,omitempty"`
	Releases   []AppUpdateRelease `json:"releases,omitempty"`
	Status     AppUpdateStatus    `json:"status"`
}

// AppUpdateInstallRequest configures an appUpdate.install call.
type AppUpdateInstallRequest struct {
	OnQuit  bool   `json:"onQuit,omitempty"`
	Version string `json:"version,omitempty"`
}

// AppUpdateInstallResult reports how appUpdate.install proceeded.
type AppUpdateInstallResult struct {
	OK              bool            `json:"ok"`
	Mode            string          `json:"mode"` // "install" | "onQuit" | "restart" | "page" | "permission" | "noop"
	Opened          bool            `json:"opened,omitempty"`
	Page            string          `json:"page,omitempty"`
	NeedsPermission bool            `json:"needsPermission,omitempty"`
	Message         string          `json:"message,omitempty"`
	Status          AppUpdateStatus `json:"status"`
}

// AppUpdateAutoRequest toggles automatic update checks and/or downloads.
type AppUpdateAutoRequest struct {
	AutomaticChecks    *bool `json:"automaticChecks,omitempty"`
	AutomaticDownloads *bool `json:"automaticDownloads,omitempty"`
}

// NativeUpdaterBackend is an optional Backend extension powered by NSGo's native
// github.com/nsgo-dev/nsgo/updater package across macOS, Windows, Linux, Android and iOS.
type NativeUpdaterBackend interface {
	AppUpdateStatus() (AppUpdateStatus, error)
	AppUpdateCheck(req AppUpdateCheckRequest) (AppUpdateCheckResult, error)
	AppUpdateInstall(req AppUpdateInstallRequest, onProgress func(AppUpdateProgress)) (AppUpdateInstallResult, error)
	AppUpdateSetAuto(req AppUpdateAutoRequest) (AppUpdateStatus, error)
	AppUpdateSetChannel(channel string) (AppUpdateStatus, error)
}

// AlarmRecord mirrors Android AlarmScheduler entries synced from the frontend.
type AlarmRecord struct {
	ID         string `json:"id"`
	Hour       int    `json:"hour"`
	Minute     int    `json:"minute"`
	RepeatDays string `json:"repeatDays"`
	Message    string `json:"message"`
	Enabled    bool   `json:"enabled"`
}

// AlarmCapabilities reports Android exact-alarm and full-screen-intent permissions.
type AlarmCapabilities struct {
	ExactAlarm       bool `json:"exactAlarm"`
	FullScreenIntent bool `json:"fullScreenIntent"`
}

// IncomingCallPayload carries a cold/warm full-screen incoming call event.
type IncomingCallPayload struct {
	Pending  bool   `json:"pending"`
	Message  string `json:"message"`
	Source   string `json:"source"`
	AlarmID  string `json:"alarmId"`
	Answered bool   `json:"answered,omitempty"`
}

// AudioBgStatus mirrors the Android foreground audio service state.
type AudioBgStatus struct {
	Running                   bool   `json:"running"`
	Capturing                 bool   `json:"capturing,omitempty"`
	BatteryOptimizationExempt bool   `json:"batteryOptimizationExempt"`
	Manufacturer              string `json:"manufacturer"`
}

// OemProfile describes Android OEM-specific autostart/popup setting pages.
type OemProfile struct {
	Vendor           string `json:"vendor"`
	HasAutostartPage bool   `json:"hasAutostartPage"`
	HasPopupPage     bool   `json:"hasPopupPage"`
}

// AndroidHostBackend is an optional Backend extension wired to android-host's
// embedded Kotlin host (AlarmReceiver, IncomingCallActivity, AudioBackgroundService, OemSettingsHelper).
type AndroidHostBackend interface {
	HasAndroidHost() bool
	AlarmSync(alarms []AlarmRecord) (AlarmCapabilities, error)
	AlarmCapabilities() (AlarmCapabilities, error)
	OpenExactAlarmSettings() error
	OpenFullScreenIntentSettings() error
	ConsumePendingCall() (*IncomingCallPayload, error)
	AudioBgStartBackground() (AudioBgStatus, error)
	AudioBgStopBackground() (AudioBgStatus, error)
	AudioBgActivateCapture() (AudioBgStatus, error)
	AudioBgDeactivateCapture() (AudioBgStatus, error)
	AudioBgGetStatus() (AudioBgStatus, error)
	AudioBgWasServiceKilled() (bool, error)
	AudioBgIsBatteryOptimizationExempt() (bool, error)
	AudioBgRequestBatteryOptimizationExemption() (AudioBgStatus, error)
	AudioBgGetOemProfile() (OemProfile, error)
	AudioBgOpenManufacturerBatterySettings() error
	AudioBgOpenBackgroundPopupSettings() error
}

// StageStatePayload carries throttled stage/pet/widget sync fields posted by the frontend.
type StageStatePayload struct {
	Skin          string   `json:"skin,omitempty"`
	Expression    string   `json:"expression,omitempty"`
	Pose          string   `json:"pose,omitempty"`
	Clip          string   `json:"clip,omitempty"`
	Speaking      *bool    `json:"speaking,omitempty"`
	Recording     *bool    `json:"recording,omitempty"`
	InCall        *bool    `json:"inCall,omitempty"`
	Focus         *bool    `json:"focus,omitempty"`
	FocusMinutes  *int     `json:"focusMinutes,omitempty"`
	FocusSessions *int     `json:"focusSessions,omitempty"`
	FocusPhase    string   `json:"focusPhase,omitempty"`
	MouthLevel    *float32 `json:"mouthLevel,omitempty"`
	Subtitle      *string  `json:"subtitle,omitempty"`
	Connection    string   `json:"connection,omitempty"`
	BackendName   string   `json:"backendName,omitempty"`
	ScenePlace    string   `json:"scenePlace,omitempty"`
	SceneTime     string   `json:"sceneTime,omitempty"`
}

// StageSyncBackend is an optional Backend extension for syncing main-window
// stage state to the native desktop pet.
type StageSyncBackend interface {
	SyncStageState(payload StageStatePayload) error
}

// PetControlRequest queries or mutates desktop pet window settings, or
// displays a transient local bubble above the desktop pet.
type PetControlRequest struct {
	// Action: "status" | "show" | "hide" | "toggle" | "update" | "toggleChat" | "bubble".
	// "toggleChat" flips the pet widget between the sprite state and the
	// expanded chat state; ChatOpen (when set) pins the state instead.
	// "bubble" shows a local bubble via showLocalBubbleWithEmotion using Text,
	// optional Emotion, and optional DurationMs (milliseconds; defaults to 5000ms).
	Action             string   `json:"action"`
	AlwaysOnTop        *bool    `json:"alwaysOnTop,omitempty"`
	AllWorkspaces      *bool    `json:"allWorkspaces,omitempty"`
	ClickThroughLocked *bool    `json:"clickThroughLocked,omitempty"`
	Passive            *bool    `json:"passive,omitempty"`
	Style              *string  `json:"style,omitempty"`
	Muted              *bool    `json:"muted,omitempty"`
	Skin               *string  `json:"skin,omitempty"`
	Scale              *float32 `json:"scale,omitempty"`
	ChatOpen           *bool    `json:"chatOpen,omitempty"`
	// Bubble payload (used when Action == "bubble").
	Text       *string `json:"text,omitempty"`
	Emotion    *string `json:"emotion,omitempty"`
	DurationMs *int    `json:"durationMs,omitempty"`
	// Duration is an optional millisecond alias accepted when DurationMs is omitted.
	Duration *int `json:"duration,omitempty"`
	// ChatURL is only used by the internal "chaturl" action: it tells the pet
	// widget where the #/pet-chat page lives (the shell sets it itself after
	// the embedded runtime boots; test harnesses pass it through here).
	ChatURL *string `json:"chatUrl,omitempty"`
}

// PetStatus reports desktop pet or mobile floating overlay availability and live preferences.
type PetStatus struct {
	Supported          bool    `json:"supported"`
	Visible            bool    `json:"visible"`
	Enabled            bool    `json:"enabled"`
	AlwaysOnTop        bool    `json:"alwaysOnTop"`
	AllWorkspaces      bool    `json:"allWorkspaces"`
	ClickThroughLocked bool    `json:"clickThroughLocked"`
	Passive            bool    `json:"passive,omitempty"`
	Mode               string  `json:"mode,omitempty"`       // "desktop" | "overlay"
	Style              string  `json:"style,omitempty"`      // "frameless" | "phone"
	Muted              bool    `json:"muted,omitempty"`
	Permission         string  `json:"permission,omitempty"` // "granted" | "denied" | "unavailable"
	Skin               string  `json:"skin"`
	Scale              float32 `json:"scale"`
	// ChatOpen is true while the pet widget shows the RINE chat state.
	ChatOpen bool   `json:"chatOpen"`
	Reason   string `json:"reason,omitempty"`
}

// OverlayPermissionResult reports Android SYSTEM_ALERT_WINDOW overlay permission state.
type OverlayPermissionResult struct {
	Status    string `json:"status"` // "granted" | "denied" | "unavailable"
	Supported bool   `json:"supported"`
	Opened    bool   `json:"opened,omitempty"`
}

// OverlayBackend is an optional Backend extension managing Android floating overlay permission & settings.
type OverlayBackend interface {
	OverlayPermission() (OverlayPermissionResult, error)
	RequestOverlayPermission() (OverlayPermissionResult, error)
	OpenOverlaySettings(preferSystem bool) (bool, error)
}

// WidgetStatusResult reports Home Screen App Widget availability and last publish timestamp.
type WidgetStatusResult struct {
	Available     bool   `json:"available"`
	CanPin        bool   `json:"canPin"`
	Kind          string `json:"kind"`
	LastUpdatedAt string `json:"lastUpdatedAt,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// WidgetRefreshResult reports an explicit App Widget timeline refresh attempt.
type WidgetRefreshResult struct {
	OK      bool   `json:"ok"`
	Updated bool   `json:"updated"`
	Kind    string `json:"kind,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// WidgetPinResult reports an Android launcher requestPinAppWidget attempt.
type WidgetPinResult struct {
	Supported bool   `json:"supported"`
	Requested bool   `json:"requested"`
	Kind      string `json:"kind,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// WidgetBackend is an optional Backend extension managing Home Screen App Widgets.
type WidgetBackend interface {
	WidgetStatus() (WidgetStatusResult, error)
	RefreshWidget() (WidgetRefreshResult, error)
	PinWidget(kind string) (WidgetPinResult, error)
}

// PipStateRequest notifies the mobile host of active realtime call state & PiP preference.
type PipStateRequest struct {
	InCall  *bool `json:"inCall,omitempty"`
	Enabled *bool `json:"enabled,omitempty"`
	Enter   bool  `json:"enter,omitempty"`
}

// PipStatusResult reports Android Picture-in-Picture support and live state.
type PipStatusResult struct {
	OK        bool `json:"ok"`
	Supported bool `json:"supported"`
	Enabled   bool `json:"enabled"`
	InCall    bool `json:"inCall"`
	Active    bool `json:"active"`
}

// PipBackend is an optional Backend extension coordinating Android call Picture-in-Picture.
type PipBackend interface {
	PipStatus() (PipStatusResult, error)
	SetPipState(req PipStateRequest) (PipStatusResult, error)
}

// VideoWatchTrackedApp describes one tracked short-video app for UI display.
type VideoWatchTrackedApp struct {
	PackageName string `json:"packageName"`
	DisplayName string `json:"displayName"`
}

// VideoWatchStatusResult reports L0 UsageStats status & today's short-video stats.
type VideoWatchStatusResult struct {
	Supported         bool                   `json:"supported"`
	Enabled           bool                   `json:"enabled"`
	Permission        string                 `json:"permission"` // "granted" | "denied" | "unavailable"
	Running           bool                   `json:"running"`
	CurrentPackage    string                 `json:"currentPackage,omitempty"`
	CurrentAppName    string                 `json:"currentAppName,omitempty"`
	IsVideoApp        bool                   `json:"isVideoApp"`
	ContinuousSeconds int64                  `json:"continuousSeconds"`
	TodayVideoSeconds int64                  `json:"todayVideoSeconds"`
	TodayPerApp       map[string]int64       `json:"todayPerApp,omitempty"`
	Thresholds        []int                  `json:"thresholds,omitempty"`
	TrackedApps       []VideoWatchTrackedApp `json:"trackedApps,omitempty"`
	LastAlertText     string                 `json:"lastAlertText,omitempty"`
	LastAlertApp      string                 `json:"lastAlertApp,omitempty"`
	LastAlertMinutes  int                    `json:"lastAlertMinutes,omitempty"`
	LastAlertAt       string                 `json:"lastAlertAt,omitempty"`
	BlacklistCount    int                    `json:"blacklistCount,omitempty"`
	Reason            string                 `json:"reason,omitempty"`
}

// SensitiveAppEntry describes one hardcoded sensitive-app blacklist item for settings inspection.
type SensitiveAppEntry struct {
	PackageName string `json:"packageName"`
	Category    string `json:"category"`
	Label       string `json:"label"`
}

// SensitiveBlacklistResult returns the read-only sensitive-app blacklist categories & entries.
type SensitiveBlacklistResult struct {
	Message string              `json:"message"`
	Total   int                 `json:"total"`
	Entries []SensitiveAppEntry `json:"entries"`
}

// VideoWatchBackend is an optional Backend extension managing Android L0 UsageStats awareness.
type VideoWatchBackend interface {
	VideoWatchStatus() (VideoWatchStatusResult, error)
	OpenUsageStatsSettings() (bool, error)
	SensitiveBlacklist() (SensitiveBlacklistResult, error)
}

// MobileLookLastResult records the latest L1 single-frame capture / commentary outcome.
type MobileLookLastResult struct {
	Status     string `json:"status,omitempty"` // "ok" | "pending_foreground" | "blocked_sensitive" | "black_screen" | "cancelled" | "denied" | "timeout" | "disabled" | "error"
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	Commentary string `json:"commentary,omitempty"`
	Emotion    string `json:"emotion,omitempty"`
	AppName    string `json:"appName,omitempty"`
	Package    string `json:"packageName,omitempty"`
	CapturedAt string `json:"capturedAt,omitempty"`
	Mode       string `json:"mode,omitempty"` // "direct-go" | "webview" | ""
	TTSPlayed  bool   `json:"ttsPlayed,omitempty"`
}

// MobileScreenStatusResult reports Android L1 MediaProjection status, session state, and last result.
type MobileScreenStatusResult struct {
	Supported        bool                  `json:"supported"`
	Enabled          bool                  `json:"enabled"`
	Busy             bool                  `json:"busy"`
	SessionActive    bool                  `json:"sessionActive"`
	SessionExpiresAt string                `json:"sessionExpiresAt,omitempty"`
	KeepSession      bool                  `json:"keepSession"`
	SessionTTLSec    int                   `json:"sessionTtlSec"`
	HasPendingFrame  bool                  `json:"hasPendingFrame"`
	LastResult       *MobileLookLastResult `json:"lastResult,omitempty"`
	Reason           string                `json:"reason,omitempty"`
}

// MobileScreenLookRequest triggers one L1 single-frame look-and-commentary run.
type MobileScreenLookRequest struct {
	Source        string `json:"source,omitempty"` // "overlay" | "system" | "stage"
	KeepSession   *bool  `json:"keepSession,omitempty"`
	SessionTTLSec *int   `json:"sessionTtlSec,omitempty"`
}

// MobileScreenLookAck carries WebView acknowledgement / completion for a screen.lookFrame event.
type MobileScreenLookAck struct {
	RequestID string `json:"requestId"`
	Status    string `json:"status"` // "accepted" | "reply" | "error"
	Text      string `json:"text,omitempty"`
	Emotion   string `json:"emotion,omitempty"`
	Message   string `json:"message,omitempty"`
}

// PendingLookFrame holds a RAM-only captured frame awaiting foreground WebView commentary.
type PendingLookFrame struct {
	Pending           bool   `json:"pending"`
	RequestID         string `json:"requestId,omitempty"`
	ImageBase64       string `json:"imageBase64,omitempty"`
	MIME              string `json:"mime,omitempty"`
	Width             int    `json:"width,omitempty"`
	Height            int    `json:"height,omitempty"`
	Bytes             int    `json:"bytes,omitempty"`
	Prompt            string `json:"prompt,omitempty"`
	ForegroundPackage string `json:"foregroundPackage,omitempty"`
	ForegroundAppName string `json:"foregroundAppName,omitempty"`
	CapturedAt        string `json:"capturedAt,omitempty"`
}

// MobileScreenSessionPrefsRequest updates single-shot vs short-session capture preference.
type MobileScreenSessionPrefsRequest struct {
	KeepSession   bool `json:"keepSession"`
	SessionTTLSec int  `json:"sessionTtlSec,omitempty"`
}

// MobileScreenBackend is an optional Backend extension managing Android L1 single-frame look-and-commentary.
type MobileScreenBackend interface {
	MobileScreenStatus() (MobileScreenStatusResult, error)
	TriggerMobileLookOnce(req MobileScreenLookRequest) (MobileLookLastResult, error)
	StopMobileScreenSession() (MobileScreenStatusResult, error)
	AckMobileScreenLook(ack MobileScreenLookAck) error
	ConsumePendingLookFrame() (PendingLookFrame, error)
	SetMobileScreenSessionPrefs(req MobileScreenSessionPrefsRequest) (MobileScreenStatusResult, error)
}

// PetControlBackend is an optional Backend extension controlling the desktop pet.
type PetControlBackend interface {
	ControlPet(req PetControlRequest) (PetStatus, error)
}

// PetHandRequest carries a normalized hand-to-pet gesture from the WebView
// hand tracker to the native desktop pet window (E2 摄像头摸立绘).
type PetHandRequest struct {
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Gesture    string  `json:"gesture"` // "pet" | "poke" | "stroke"
	Inside     bool    `json:"inside,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	TS         int64   `json:"ts,omitempty"`
}

// PetHandResult reports whether the desktop pet accepted the hand gesture.
type PetHandResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

// PetHandBackend is an optional Backend extension forwarding hand-to-pet
// gestures to the native desktop pet.
type PetHandBackend interface {
	HandlePetHand(req PetHandRequest) (PetHandResult, error)
}

// HotKeyUpdateRequest toggles or rebinds a global desktop hotkey.
type HotKeyUpdateRequest struct {
	ID          string  `json:"id"`
	Enabled     *bool   `json:"enabled,omitempty"`
	Combination *string `json:"combination,omitempty"`
}

// HotKeyBackend is an optional Backend extension managing global desktop hotkeys.
type HotKeyBackend interface {
	UpdateHotKey(req HotKeyUpdateRequest) ([]HotKeyCap, error)
}

// BridgeOptions configures a WebView message Bridge.
type BridgeOptions struct {
	Host               Backend
	Capabilities       func() CapabilitiesSnapshot
	Send               func(msg []byte)
	AllowedOrigins     []string
	OnLog              func(format string, args ...any)
	EnableReplayBuffer bool
	Now                func() time.Time
}

const bridgeLookFrameEventTTL = 60 * time.Second

type queuedBridgeEvent struct {
	event     string
	payload   []byte
	expiresAt time.Time
}

// Bridge validates origins, decodes bridge requests, dispatches ops to Host,
// and encodes replies with source:"bridge".
type Bridge struct {
	host               Backend
	capabilities       func() CapabilitiesSnapshot
	send               func(msg []byte)
	allowedOrigins     []string
	onLog              func(format string, args ...any)
	enableReplayBuffer bool
	nowFn              func() time.Time

	replayMu     sync.Mutex
	pageReady    bool
	stickyEvents map[string][]byte
	queuedEvents []queuedBridgeEvent
}

// NewBridge builds a Bridge with default loopback allowed origins.
func NewBridge(opts BridgeOptions) *Bridge {
	origins := opts.AllowedOrigins
	if len(origins) == 0 {
		origins = []string{"http://127.0.0.1:", "http://localhost:"}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Bridge{
		host:               opts.Host,
		capabilities:       opts.Capabilities,
		send:               opts.Send,
		allowedOrigins:     origins,
		onLog:              opts.OnLog,
		enableReplayBuffer: opts.EnableReplayBuffer,
		nowFn:              nowFn,
		stickyEvents:       make(map[string][]byte),
	}
}

func (b *Bridge) logf(format string, args ...any) {
	if b.onLog != nil {
		b.onLog(format, args...)
	}
}

// OriginAllowed reports whether origin matches one of the configured allowed
// loopback origins. Entries are either exact origins ("http://127.0.0.1:39200")
// or scheme://host: patterns ("http://127.0.0.1:", "http://localhost:") that
// accept any port on that host. Matching compares parsed scheme, host and port,
// so lookalikes such as "http://127.0.0.1:39200.evil.com" are rejected.
func (b *Bridge) OriginAllowed(origin string) bool {
	u, ok := parseOrigin(origin)
	if !ok {
		return false
	}
	for _, pattern := range b.allowedOrigins {
		if originMatchesPattern(u, pattern) {
			return true
		}
	}
	return false
}

type parsedOrigin struct {
	scheme string
	host   string
	port   string
}

// parseOrigin parses an http(s) origin ("scheme://host[:port]") with no path,
// query, fragment or userinfo. The URL origin form "null" is never allowed.
func parseOrigin(raw string) (parsedOrigin, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "null") {
		return parsedOrigin{}, false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return parsedOrigin{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return parsedOrigin{}, false
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return parsedOrigin{}, false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return parsedOrigin{}, false
	}
	return parsedOrigin{scheme: scheme, host: host, port: u.Port()}, true
}

func originMatchesPattern(o parsedOrigin, pattern string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	anyPort := strings.HasSuffix(p, ":") && !strings.HasSuffix(p, "://")
	base := strings.TrimSuffix(p, ":")
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	if strings.ToLower(u.Scheme) != o.scheme || strings.ToLower(u.Hostname()) != o.host || u.User != nil {
		return false
	}
	if anyPort {
		return true
	}
	return u.Port() == o.port
}

// HandleMessage processes an inbound message from the WebView page.
// Returns (reply, true) for valid requests and invokes Send when configured.
func (b *Bridge) HandleMessage(origin, data string) ([]byte, bool) {
	if !b.OriginAllowed(origin) {
		b.logf("host bridge: dropped message from disallowed origin %q", origin)
		return nil, false
	}
	var req Request
	if err := json.Unmarshal([]byte(data), &req); err != nil {
		b.logf("host bridge: invalid JSON: %v", err)
		return nil, false
	}
	if strings.TrimSpace(req.ID) == "" {
		return nil, false
	}

	resp := b.dispatch(req)
	resp.ID = req.ID
	resp.Source = "bridge"

	reply, err := json.Marshal(resp)
	if err != nil {
		return nil, false
	}
	if b.send != nil {
		b.send(reply)
	}
	return reply, true
}

func isStickyEvent(event string) bool {
	switch event {
	case "backend.changed", "app.stateChange", "network.change", "appUpdate.status":
		return true
	default:
		return false
	}
}

func isQueueableEvent(event string) bool {
	switch event {
	case "amadeusIncomingCall", "reminder.deliveryFailed", "reminder.stageNotice",
		"file.dropped", "pet.quickAction", "pet.overlayEnded", "dialog.focusInput",
		"pip.modeChanged", "videoWatch.update", "videoWatch.threshold",
		"screen.lookFrame", "screen.lookResult", "screen.sessionEnded":
		return true
	default:
		return false
	}
}

func queuedEventTTL(event string) time.Duration {
	if event == "screen.lookFrame" {
		return bridgeLookFrameEventTTL
	}
	return 0
}

func (b *Bridge) pruneExpiredQueuedLocked(now time.Time) {
	if len(b.queuedEvents) == 0 {
		return
	}
	kept := b.queuedEvents[:0]
	for _, ev := range b.queuedEvents {
		if !ev.expiresAt.IsZero() && now.After(ev.expiresAt) {
			continue
		}
		kept = append(kept, ev)
	}
	b.queuedEvents = kept
}

// DropQueuedEvent removes any buffered replay events matching [event] (for example
// dropping a queued screen.lookFrame once ConsumePendingLook/AckLook claims it).
func (b *Bridge) DropQueuedEvent(event string) int {
	if b == nil || strings.TrimSpace(event) == "" {
		return 0
	}
	b.replayMu.Lock()
	defer b.replayMu.Unlock()
	if len(b.queuedEvents) == 0 {
		return 0
	}
	removed := 0
	kept := b.queuedEvents[:0]
	for _, ev := range b.queuedEvents {
		if ev.event == event {
			removed++
			continue
		}
		kept = append(kept, ev)
	}
	b.queuedEvents = kept
	return removed
}

// ResetReady marks the WebView page as unready (for example when reloading after
// a renderer crash) so subsequent events buffer until bridge.ready fires again.
func (b *Bridge) ResetReady() {
	b.replayMu.Lock()
	b.pageReady = false
	b.replayMu.Unlock()
}

// MarkReady marks the page ready and replays buffered sticky + unexpired queued events in order.
func (b *Bridge) MarkReady() int {
	now := b.nowFn()
	b.replayMu.Lock()
	b.pageReady = true
	b.pruneExpiredQueuedLocked(now)
	var toSend [][]byte
	for _, name := range []string{"backend.changed", "app.stateChange", "network.change", "appUpdate.status"} {
		if raw, ok := b.stickyEvents[name]; ok {
			toSend = append(toSend, raw)
		}
	}
	if len(b.queuedEvents) > 0 {
		for _, ev := range b.queuedEvents {
			toSend = append(toSend, ev.payload)
		}
		b.queuedEvents = nil
	}
	b.replayMu.Unlock()

	if b.send != nil {
		for _, raw := range toSend {
			b.send(raw)
		}
	}
	return len(toSend)
}

// EmitEvent pushes an unsolicited event (no id) to the WebView page. When
// EnableReplayBuffer is active, events arriving before bridge.ready are
// buffered (with 60s TTL enforcement for screen.lookFrame) and replayed once
// the page confirms readiness.
func (b *Bridge) EmitEvent(event string, data any) {
	if b.send == nil || strings.TrimSpace(event) == "" {
		return
	}
	msg, err := json.Marshal(Response{
		Event:  event,
		Data:   data,
		Source: "bridge",
	})
	if err != nil {
		return
	}
	if !b.enableReplayBuffer {
		b.send(msg)
		return
	}
	now := b.nowFn()
	b.replayMu.Lock()
	if isStickyEvent(event) {
		b.stickyEvents[event] = msg
	}
	if !b.pageReady {
		if isQueueableEvent(event) {
			b.pruneExpiredQueuedLocked(now)
			// Keep at most one queued screen.lookFrame so stale frames never pile up.
			if event == "screen.lookFrame" && len(b.queuedEvents) > 0 {
				kept := b.queuedEvents[:0]
				for _, ev := range b.queuedEvents {
					if ev.event != "screen.lookFrame" {
						kept = append(kept, ev)
					}
				}
				b.queuedEvents = kept
			}
			if len(b.queuedEvents) >= 32 {
				b.queuedEvents = b.queuedEvents[1:]
			}
			var exp time.Time
			if ttl := queuedEventTTL(event); ttl > 0 {
				exp = now.Add(ttl)
			}
			b.queuedEvents = append(b.queuedEvents, queuedBridgeEvent{
				event:     event,
				payload:   msg,
				expiresAt: exp,
			})
		}
		b.replayMu.Unlock()
		return
	}
	b.replayMu.Unlock()
	b.send(msg)
}

func (b *Bridge) dispatch(req Request) Response {
	if req.Op == "bridge.ready" {
		replayed := b.MarkReady()
		return Response{OK: true, Result: map[string]any{"ok": true, "replayed": replayed}}
	}
	if req.Op == "system.capabilities" {
		if b.capabilities != nil {
			return Response{OK: true, Result: b.capabilities()}
		}
		if b.host != nil {
			return Response{OK: true, Result: b.host.Capabilities()}
		}
		return errResp("unavailable", "capabilities unavailable")
	}

	if b.host == nil {
		return errResp("unavailable", "host backend unavailable")
	}

	switch req.Op {
	case "notify":
		var args struct {
			Title     string `json:"title"`
			Body      string `json:"body"`
			ID        string `json:"id"`
			Silent    bool   `json:"silent"`
			SoundName string `json:"soundName"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		body := strings.TrimSpace(args.Body)
		if body == "" {
			return errResp("invalid_args", "body is required")
		}
		title := strings.TrimSpace(args.Title)
		if title == "" {
			title = "Amadeus"
		}
		id := strings.TrimSpace(args.ID)
		if id == "" {
			id = "amadeus:bridge:" + req.ID
		}
		shown, err := b.host.Notify(NotifyRequest{
			ID:        id,
			Title:     title,
			Body:      body,
			Silent:    args.Silent,
			SoundName: strings.TrimSpace(args.SoundName),
		})
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"shown": shown}}

	case "notification.permission":
		status, err := b.host.NotificationPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "notification.request":
		status, err := b.host.RequestNotificationPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.status":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		status, err := b.host.PermissionStatus(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.request":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		status, err := b.host.RequestPermission(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"status": status}}

	case "permission.openSettings":
		var args struct {
			Name string `json:"name"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !system.ValidPermissionName(args.Name) {
			return errResp("invalid_args", fmt.Sprintf("unknown permission: %s", args.Name))
		}
		opened, err := b.host.OpenPermissionSettings(args.Name)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "clipboard.read":
		text, err := b.host.ClipboardRead()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"text": text}}

	case "clipboard.write":
		var args struct {
			Text string `json:"text"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := b.host.ClipboardWrite(args.Text); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "openUrl":
		var args struct {
			URL string `json:"url"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !AllowedURL(args.URL) {
			return errResp("denied", "URL scheme is not allowed")
		}
		opened, err := b.host.OpenURL(args.URL)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "keepAwake":
		var args struct {
			On bool `json:"on"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := b.host.KeepAwake(args.On); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "device.status":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "device.status unsupported")
		}
		st, err := dev.DeviceStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "statusBar.set":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "statusBar.set unsupported")
		}
		var args struct {
			Mode      string `json:"mode"`
			Immersive *bool  `json:"immersive"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := dev.SetStatusBar(strings.TrimSpace(args.Mode), args.Immersive); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "haptics":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "haptics unsupported")
		}
		var args struct {
			Style string `json:"style"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := dev.PlayHaptic(strings.TrimSpace(args.Style)); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "keyboard.hide":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "keyboard.hide unsupported")
		}
		if err := dev.HideKeyboard(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "app.exit":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "app.exit unsupported")
		}
		if err := dev.ExitApp(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "location.current":
		dev, ok := b.host.(DeviceBackend)
		if !ok {
			return errResp("unsupported", "location.current unsupported")
		}
		loc, err := dev.Locate()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: loc}

	case "file.pickImages":
		picker, ok := b.host.(MediaPickerBackend)
		if !ok {
			return errResp("unsupported", "file.pickImages unsupported")
		}
		var args PickImagesRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		files, err := picker.PickImages(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		if files == nil {
			files = []PickedFileInfo{}
		}
		return Response{OK: true, Result: map[string]any{"files": files}}

	case "file.pickFiles":
		picker, ok := b.host.(MediaPickerBackend)
		if !ok {
			return errResp("unsupported", "file.pickFiles unsupported")
		}
		var args PickFilesRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		files, err := picker.PickFiles(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		if files == nil {
			files = []PickedFileInfo{}
		}
		return Response{OK: true, Result: map[string]any{"files": files}}

	case "camera.takePhoto":
		picker, ok := b.host.(MediaPickerBackend)
		if !ok {
			return errResp("unsupported", "camera.takePhoto unsupported")
		}
		var args TakePhotoRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		photo, err := picker.TakePhoto(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"file": photo}}

	case "appUpdate.canInstall":
		upd, ok := b.host.(AppUpdateBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.canInstall unsupported")
		}
		allowed, err := upd.CanInstallPackages()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"allowed": allowed}}

	case "appUpdate.openInstallSettings":
		upd, ok := b.host.(AppUpdateBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.openInstallSettings unsupported")
		}
		opened, err := upd.OpenInstallSettings()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "appUpdate.downloadAndInstall":
		upd, ok := b.host.(AppUpdateBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.downloadAndInstall unsupported")
		}
		var args struct {
			URL string `json:"url"`
			MD5 string `json:"md5"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if !allowedDownloadURL(args.URL) {
			return errResp("denied", "download URL must use https or loopback http")
		}
		err := upd.DownloadAndInstallAPK(strings.TrimSpace(args.URL), strings.TrimSpace(args.MD5), func(p AppUpdateProgress) {
			b.EmitEvent("appUpdate.progress", p)
		})
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "appUpdate.status":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.status unsupported")
		}
		st, err := upd.AppUpdateStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "appUpdate.check":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.check unsupported")
		}
		var args AppUpdateCheckRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := upd.AppUpdateCheck(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "appUpdate.install":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.install unsupported")
		}
		var args AppUpdateInstallRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := upd.AppUpdateInstall(args, func(p AppUpdateProgress) {
			b.EmitEvent("appUpdate.progress", p)
		})
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "appUpdate.setAuto":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.setAuto unsupported")
		}
		var args AppUpdateAutoRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if args.AutomaticChecks == nil && args.AutomaticDownloads == nil {
			return errResp("invalid_args", "automaticChecks or automaticDownloads is required")
		}
		st, err := upd.AppUpdateSetAuto(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "appUpdate.setChannel":
		upd, ok := b.host.(NativeUpdaterBackend)
		if !ok {
			return errResp("unsupported", "appUpdate.setChannel unsupported")
		}
		var args struct {
			Channel string `json:"channel"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		ch := strings.TrimSpace(args.Channel)
		if ch != "" && !validUpdateChannel(ch) {
			return errResp("invalid_args", "channel must start with letter/digit and use only letters, digits, '.', '-', '_'")
		}
		st, err := upd.AppUpdateSetChannel(ch)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "stage.syncState":
		syncer, ok := b.host.(StageSyncBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"ok": true}}
		}
		var args StageStatePayload
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := syncer.SyncStageState(args); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "pet.control":
		pet, ok := b.host.(PetControlBackend)
		if !ok {
			return Response{OK: true, Result: PetStatus{Supported: false, Reason: "仅桌面端支持透明桌宠"}}
		}
		var args PetControlRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if strings.EqualFold(strings.TrimSpace(args.Action), PetControlActionBubble) {
			if args.Text == nil || strings.TrimSpace(*args.Text) == "" {
				return errResp("invalid_args", "text is required for bubble action")
			}
		}
		st, err := pet.ControlPet(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}

	case "pet.hand":
		ph, ok := b.host.(PetHandBackend)
		if !ok {
			return Response{OK: true, Result: PetHandResult{Accepted: false, Reason: "仅桌面端支持透明桌宠"}}
		}
		var args PetHandRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := ph.HandlePetHand(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "hotkeys.update":
		hk, ok := b.host.(HotKeyBackend)
		if !ok {
			return errResp("unsupported", "global hotkeys unsupported on this platform")
		}
		var args HotKeyUpdateRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		list, err := hk.UpdateHotKey(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"hotkeys": list}}

	case "overlay.permission":
		ov, ok := b.host.(OverlayBackend)
		if !ok {
			return Response{OK: true, Result: OverlayPermissionResult{Status: "unavailable", Supported: false}}
		}
		res, err := ov.OverlayPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "overlay.requestPermission":
		ov, ok := b.host.(OverlayBackend)
		if !ok {
			return Response{OK: true, Result: OverlayPermissionResult{Status: "unavailable", Supported: false}}
		}
		res, err := ov.RequestOverlayPermission()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "overlay.openSettings":
		ov, ok := b.host.(OverlayBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"opened": false}}
		}
		var args struct {
			PreferSystem bool `json:"preferSystem"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		opened, err := ov.OpenOverlaySettings(args.PreferSystem)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "widget.status":
		wb, ok := b.host.(WidgetBackend)
		if !ok {
			return Response{OK: true, Result: WidgetStatusResult{Available: false, CanPin: false, Kind: "companion"}}
		}
		res, err := wb.WidgetStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "widget.refresh":
		wb, ok := b.host.(WidgetBackend)
		if !ok {
			return Response{OK: true, Result: WidgetRefreshResult{OK: true, Updated: false, Reason: "当前平台不支持桌面小组件"}}
		}
		res, err := wb.RefreshWidget()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "widget.pin":
		wb, ok := b.host.(WidgetBackend)
		if !ok {
			return Response{OK: true, Result: WidgetPinResult{Supported: false, Requested: false, Reason: "当前平台不支持一键添加小组件"}}
		}
		var args struct {
			Kind string `json:"kind"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := wb.PinWidget(strings.TrimSpace(args.Kind))
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "pip.status":
		pb, ok := b.host.(PipBackend)
		if !ok {
			return Response{OK: true, Result: PipStatusResult{OK: true, Supported: false}}
		}
		res, err := pb.PipStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "pip.setState":
		pb, ok := b.host.(PipBackend)
		if !ok {
			return Response{OK: true, Result: PipStatusResult{OK: true, Supported: false}}
		}
		var args PipStateRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := pb.SetPipState(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "videoWatch.status":
		vw, ok := b.host.(VideoWatchBackend)
		if !ok {
			return Response{OK: true, Result: VideoWatchStatusResult{Supported: false, Permission: "unavailable", Reason: "仅 Android 端支持刷视频时长感知"}}
		}
		res, err := vw.VideoWatchStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "videoWatch.openUsageSettings":
		vw, ok := b.host.(VideoWatchBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"opened": false}}
		}
		opened, err := vw.OpenUsageStatsSettings()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"opened": opened}}

	case "videoWatch.blacklist":
		vw, ok := b.host.(VideoWatchBackend)
		if !ok {
			return Response{OK: true, Result: SensitiveBlacklistResult{Message: "这个页面不方便看哦", Entries: []SensitiveAppEntry{}}}
		}
		res, err := vw.SensitiveBlacklist()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.mobileStatus":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileScreenStatusResult{Supported: false, Reason: "仅 Android 端支持按需单帧看屏点评"}}
		}
		res, err := ms.MobileScreenStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.lookOnce":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileLookLastResult{Status: "error", Code: ScreenCaptureErrUnsupported, Message: "仅 Android 端支持按需单帧看屏点评"}}
		}
		var args MobileScreenLookRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := ms.TriggerMobileLookOnce(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.stopSession":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileScreenStatusResult{Supported: false}}
		}
		res, err := ms.StopMobileScreenSession()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.lookAck":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: map[string]any{"ok": true}}
		}
		var args MobileScreenLookAck
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		if err := ms.AckMobileScreenLook(args); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}

	case "screen.consumePendingLook":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: PendingLookFrame{Pending: false}}
		}
		res, err := ms.ConsumePendingLookFrame()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "screen.setSessionPrefs":
		ms, ok := b.host.(MobileScreenBackend)
		if !ok {
			return Response{OK: true, Result: MobileScreenStatusResult{Supported: false}}
		}
		var args MobileScreenSessionPrefsRequest
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		res, err := ms.SetMobileScreenSessionPrefs(args)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: res}

	case "alarm.sync", "alarm.capabilities", "alarm.openExactSettings", "alarm.openFullScreenSettings",
		"call.consumePending",
		"audioBg.startBackground", "audioBg.stopBackground", "audioBg.activateCapture", "audioBg.deactivateCapture",
		"audioBg.getStatus", "audioBg.wasServiceKilled", "audioBg.isBatteryOptimizationExempt",
		"audioBg.requestBatteryOptimizationExemption", "audioBg.getOemProfile",
		"audioBg.openManufacturerBatterySettings", "audioBg.openBackgroundPopupSettings":
		return b.dispatchAndroidHost(req)

	default:
		return errResp("unsupported", fmt.Sprintf("unsupported op: %s", req.Op))
	}
}

func (b *Bridge) dispatchAndroidHost(req Request) Response {
	ah, ok := b.host.(AndroidHostBackend)
	if !ok {
		return errResp("unsupported", fmt.Sprintf("unsupported op: %s", req.Op))
	}
	switch req.Op {
	case "alarm.sync":
		var args struct {
			Alarms []AlarmRecord `json:"alarms"`
		}
		if err := unmarshalArgs(req.Args, &args); err != nil {
			return errResp("invalid_args", err.Error())
		}
		caps, err := ah.AlarmSync(args.Alarms)
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: caps}
	case "alarm.capabilities":
		caps, err := ah.AlarmCapabilities()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: caps}
	case "alarm.openExactSettings":
		if err := ah.OpenExactAlarmSettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	case "alarm.openFullScreenSettings":
		if err := ah.OpenFullScreenIntentSettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	case "call.consumePending":
		call, err := ah.ConsumePendingCall()
		if err != nil {
			return errResp("failed", err.Error())
		}
		if call == nil {
			return Response{OK: true, Result: IncomingCallPayload{Pending: false}}
		}
		return Response{OK: true, Result: call}
	case "audioBg.startBackground":
		st, err := ah.AudioBgStartBackground()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.stopBackground":
		st, err := ah.AudioBgStopBackground()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.activateCapture":
		st, err := ah.AudioBgActivateCapture()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.deactivateCapture":
		st, err := ah.AudioBgDeactivateCapture()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.getStatus":
		st, err := ah.AudioBgGetStatus()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.wasServiceKilled":
		killed, err := ah.AudioBgWasServiceKilled()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"killed": killed}}
	case "audioBg.isBatteryOptimizationExempt":
		exempt, err := ah.AudioBgIsBatteryOptimizationExempt()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"exempt": exempt}}
	case "audioBg.requestBatteryOptimizationExemption":
		st, err := ah.AudioBgRequestBatteryOptimizationExemption()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: st}
	case "audioBg.getOemProfile":
		prof, err := ah.AudioBgGetOemProfile()
		if err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: prof}
	case "audioBg.openManufacturerBatterySettings":
		if err := ah.AudioBgOpenManufacturerBatterySettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	case "audioBg.openBackgroundPopupSettings":
		if err := ah.AudioBgOpenBackgroundPopupSettings(); err != nil {
			return errResp("failed", err.Error())
		}
		return Response{OK: true, Result: map[string]any{"ok": true}}
	default:
		return errResp("unsupported", fmt.Sprintf("unsupported op: %s", req.Op))
	}
}

func allowedDownloadURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		h := strings.ToLower(u.Hostname())
		return h == "127.0.0.1" || h == "localhost"
	default:
		return false
	}
}

func validUpdateChannel(name string) bool {
	if len(name) == 0 || len(name) > 32 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case i > 0 && (c == '.' || c == '-' || c == '_'):
		default:
			return false
		}
	}
	return true
}

func unmarshalArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func errResp(code, msg string) Response {
	return Response{
		OK:    false,
		Error: &ErrorBody{Code: code, Message: msg},
	}
}

// reminderHostAdapter bridges host.Backend to system.Host.
type reminderHostAdapter struct {
	backend Backend
}

// NewReminderHost adapts a host.Backend to system.Host for ReminderService.
func NewReminderHost(b Backend) system.Host {
	return reminderHostAdapter{backend: b}
}

// Notify forwards the full notification (including Silent/SoundName). A
// notification the OS did not take (shown=false) is reported as an error so the
// reminder scheduler records the delivery as failed instead of fired.
func (a reminderHostAdapter) Notify(n system.Notification) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	shown, err := a.backend.Notify(NotifyRequest{
		ID:        n.ID,
		Title:     n.Title,
		Body:      n.Body,
		Silent:    n.Silent,
		SoundName: n.SoundName,
	})
	if err != nil {
		return err
	}
	if !shown {
		return fmt.Errorf("notification was not shown (system refused or notification service unavailable)")
	}
	return nil
}

func (a reminderHostAdapter) NotificationPermission() (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.NotificationPermission()
}

func (a reminderHostAdapter) RequestNotificationPermission() (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.RequestNotificationPermission()
}

func (a reminderHostAdapter) PermissionStatus(name string) (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.PermissionStatus(name)
}

func (a reminderHostAdapter) RequestPermission(name string) (string, error) {
	if a.backend == nil {
		return "unavailable", fmt.Errorf("host backend unavailable")
	}
	return a.backend.RequestPermission(name)
}

func (a reminderHostAdapter) OpenPermissionSettings(name string) (bool, error) {
	if a.backend == nil {
		return false, fmt.Errorf("host backend unavailable")
	}
	return a.backend.OpenPermissionSettings(name)
}

func (a reminderHostAdapter) OpenURL(u string) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	_, err := a.backend.OpenURL(u)
	return err
}

func (a reminderHostAdapter) ClipboardRead() (string, error) {
	if a.backend == nil {
		return "", fmt.Errorf("host backend unavailable")
	}
	return a.backend.ClipboardRead()
}

func (a reminderHostAdapter) ClipboardWrite(text string) error {
	if a.backend == nil {
		return fmt.Errorf("host backend unavailable")
	}
	return a.backend.ClipboardWrite(text)
}
