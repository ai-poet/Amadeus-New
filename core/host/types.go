package host

import "context"

// Backend interfaces and JSON DTOs exchanged between the embedded WebView
// bridge and platform host implementations (desktop/mobile).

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
// awareness (2-2 看屏轻量版「你在干嘛」): the frontmost application's name,
// whether it is full screen, and how long the user has been idle.
// Privacy: only these fields are read — no screenshots, no window titles,
// no upload; the value is only returned to the explicit local screenOnce request.
type ForegroundStatus struct {
	Available   bool     `json:"available"`
	Reason      string   `json:"reason,omitempty"`
	AppName     string   `json:"appName,omitempty"`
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
	DownloadAndInstallAPK(ctx context.Context, candidateID string, onProgress func(AppUpdateProgress)) error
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
	CandidateID        string             `json:"candidateId,omitempty"`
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
	CandidateID string             `json:"candidateId,omitempty"`
	Found       bool               `json:"found"`
	App         string             `json:"app,omitempty"`
	Current     string             `json:"current,omitempty"`
	Version     string             `json:"version,omitempty"`
	Build       string             `json:"build,omitempty"`
	Channel     string             `json:"channel,omitempty"`
	Published   string             `json:"published,omitempty"`
	Page        string             `json:"page,omitempty"`
	Notes       string             `json:"notes,omitempty"`
	Size        int64              `json:"size,omitempty"`
	CanInstall  bool               `json:"canInstall"`
	Restart     bool               `json:"restart,omitempty"`
	Shown       bool               `json:"shown,omitempty"`
	Managed     string             `json:"managed"`
	Store       string             `json:"store,omitempty"`
	Releases    []AppUpdateRelease `json:"releases,omitempty"`
	Status      AppUpdateStatus    `json:"status"`
}

// AppUpdateInstallRequest configures an appUpdate.install call.
type AppUpdateInstallRequest struct {
	CandidateID string          `json:"candidateId,omitempty"`
	OnQuit      bool            `json:"onQuit,omitempty"`
	Context     context.Context `json:"-"`
}

// AppUpdateInstallResult reports how appUpdate.install proceeded.
type AppUpdateInstallResult struct {
	State           string          `json:"state,omitempty"`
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
	Appointments      []Appointment `json:"appointments,omitempty"`
	LocalAppointments bool          `json:"localAppointments,omitempty"`
	Notifications     *bool         `json:"notifications,omitempty"`
	ExactAlarm        bool          `json:"exactAlarm"`
	FullScreenIntent  bool          `json:"fullScreenIntent"`
}

// IncomingCallPayload carries a cold/warm full-screen incoming call event.
type IncomingCallPayload struct {
	ContactIDs
	Local     bool   `json:"local,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	Pending   bool   `json:"pending"`
	Message   string `json:"message"`
	Source    string `json:"source"`
	AlarmID   string `json:"alarmId"`
	Answered  bool   `json:"answered,omitempty"`
}

// AudioBgStatus mirrors the Android foreground audio service state.
type AudioBgStatus struct {
	Epoch                     uint64 `json:"epoch,omitempty"`
	Released                  *bool  `json:"released,omitempty"`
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
	Contact       *ContactCommand `json:"contact,omitempty"`
	Cue           *PlayCue        `json:"cue,omitempty"`
	MainVisible   *bool           `json:"mainVisible,omitempty"`
	IdleEnabled   *bool           `json:"idleEnabled,omitempty"`
	StageBusy     *bool           `json:"stageBusy,omitempty"`
	History       *IdleHistory    `json:"history,omitempty"`
	OwnerEpoch    uint64          `json:"ownerEpoch,omitempty"`
	Pull          bool            `json:"pull,omitempty"`
	Skin          string          `json:"skin,omitempty"`
	Expression    string          `json:"expression,omitempty"`
	Pose          string          `json:"pose,omitempty"`
	Clip          string          `json:"clip,omitempty"`
	Speaking      *bool           `json:"speaking,omitempty"`
	Recording     *bool           `json:"recording,omitempty"`
	InCall        *bool           `json:"inCall,omitempty"`
	Focus         *bool           `json:"focus,omitempty"`
	FocusMinutes  *int            `json:"focusMinutes,omitempty"`
	FocusSessions *int            `json:"focusSessions,omitempty"`
	FocusPhase    string          `json:"focusPhase,omitempty"`
	MouthLevel    *float32        `json:"mouthLevel,omitempty"`
	Subtitle      *string         `json:"subtitle,omitempty"`
	Connection    string          `json:"connection,omitempty"`
	BackendName   string          `json:"backendName,omitempty"`
	ScenePlace    string          `json:"scenePlace,omitempty"`
	SceneTime     string          `json:"sceneTime,omitempty"`
	StateSubject  string          `json:"stateSubject,omitempty"`
	ChatActivity  bool            `json:"chatActivity,omitempty"`
	SummaryDay    string          `json:"summaryDay,omitempty"`
	DailySummary  *string         `json:"dailySummary,omitempty"`
	TodoCount     *int            `json:"todoCount,omitempty"`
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
	Mode               string  `json:"mode,omitempty"`  // "desktop" | "overlay"
	Style              string  `json:"style,omitempty"` // "frameless" | "phone"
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
	Stopping           bool                  `json:"stopping,omitempty"`
	ReleaseUnconfirmed bool                  `json:"releaseUnconfirmed,omitempty"`
	StopReason         string                `json:"stopReason,omitempty"`
	Released           *bool                 `json:"released,omitempty"`
	Epoch              uint64                `json:"epoch,omitempty"`
	Supported          bool                  `json:"supported"`
	Enabled            bool                  `json:"enabled"`
	Busy               bool                  `json:"busy"`
	SessionActive      bool                  `json:"sessionActive"`
	SessionExpiresAt   string                `json:"sessionExpiresAt,omitempty"`
	KeepSession        bool                  `json:"keepSession"`
	SessionTTLSec      int                   `json:"sessionTtlSec"`
	HasPendingFrame    bool                  `json:"hasPendingFrame"`
	LastResult         *MobileLookLastResult `json:"lastResult,omitempty"`
	Reason             string                `json:"reason,omitempty"`
}

// MobileScreenLookRequest triggers one L1 single-frame look-and-commentary run.
type MobileScreenLookRequest struct {
	PreviousLooks []string `json:"previousLooks,omitempty"` // Stage only, two short RAM-only summaries
	Source        string   `json:"source,omitempty"`        // "overlay" | "system" | "stage"
	KeepSession   *bool    `json:"keepSession,omitempty"`
	SessionTTLSec *int     `json:"sessionTtlSec,omitempty"`
}

// MobileScreenLookAck carries WebView acknowledgement / completion for a screen.lookFrame event.
type MobileScreenLookAck struct {
	RequestID string `json:"requestId"`
	Status    string `json:"status"` // "accepted" | "sending" | "reply" | "error"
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

// PetHandRequest carries a normalized hand-to-pet gesture or fingertip gaze
// coordinate from the WebView hand tracker to the native desktop pet window
// (E2 摄像头摸立绘 + 摄像头手势 2.0 视线跟随).
type PetHandRequest struct {
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Gesture    string  `json:"gesture"` // "pet" | "poke" | "stroke" | "wave" | "heart" | "palm_stop" | "look_point" | ""
	Inside     bool    `json:"inside,omitempty"`
	Visible    *bool   `json:"visible,omitempty"`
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

type MediaRequest struct {
	StartContext context.Context `json:"-"`
	Resource     string          `json:"resource"`
	SessionID    string          `json:"sessionId"`
	Epoch        uint64          `json:"epoch"`
	Released     bool            `json:"released"`
}

// QuoteProjection is local-only. Subject is an opaque per-account/role key.
// Deadlines are Unix milliseconds. Clears retain the revision as a tombstone.
type QuoteProjection struct {
	Profile      string `json:"profile,omitempty"`
	Redacted     bool   `json:"redacted"`
	Subject      string `json:"subject"`
	OccurrenceID string `json:"occurrenceId"`
	InvitationID string `json:"invitationId,omitempty"`
	ActionID     string `json:"actionId,omitempty"`
	Revision     uint64 `json:"revision"`
	Text         string `json:"text"`
	ExpiresAt    int64  `json:"expiresAt"`
	Kind         string `json:"kind"`
}
