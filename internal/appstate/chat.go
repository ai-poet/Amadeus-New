package appstate

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	mrand "math/rand/v2"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/media"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

const (
	abortSilenceWindow = 2500 * time.Millisecond
	maxChatMessages    = 300
	idleGreetingAfter  = 2 * time.Hour
	selfReviewTurns    = 10
	permissionsSeenKey = "permissionsSeen"
)

// awaitingReplyFuse bounds how long SendText/SendImage waits for a reply before timing out.
// Defined as a package var so unit tests can shorten the fuse cleanly.
var awaitingReplyFuse = 30 * time.Second

// ChatMessage is one rendered bubble in StageView / HistoryView / TogetherView.
type ChatMessage struct {
	ID        string `json:"id"`
	ServerID  string `json:"serverId,omitempty"`
	Role      string `json:"role"` // "user" | "assistant"
	Text      string `json:"text"`
	At        int64  `json:"at"`
	SessionID string `json:"sessionId,omitempty"`
	ImageData []byte `json:"-"`
	ImageURL  string `json:"imageUrl,omitempty"`
	Pending   bool   `json:"pending,omitempty"`
	Failed    bool   `json:"failed,omitempty"`
}

// ToastMessage is one transient notification banner.
type ToastMessage struct {
	ID    uint64
	Text  string
	Kind  string // "info" | "success" | "error"
}

// DesktopHostHooks bridges optional desktop-only services (reminders & system capabilities)
// injected by cmd/amadeus-nsgo on desktop targets; nil on mobile targets.
type DesktopHostHooks struct {
	PlatformName   string
	LocalMCPClient *mcp.Client
	ListReminders  func() []system.Reminder
	CreateReminder func(r system.Reminder) (system.Reminder, error)
	DeleteReminder func(id string) error
	GetCapabilities func() (config.SystemCapabilities, bool, string)
	SetCapabilities func(caps config.SystemCapabilities) error
}

// AppSnapshot is a coarse UI state snapshot pushed to NSGo signals via cx.Post.
type AppSnapshot struct {
	Version          uint64
	Connection       wsclient.ConnectionState
	BackendMode      backend.BackendMode
	SessionID        string
	AgentID          string
	Messages         []ChatMessage
	Speaking         bool
	AwaitingReply    bool
	Recording        bool
	Muted            bool
	RealtimeCall     bool
	Loner            bool
	Level            float64
	Emotion          stage.Emotion
	EmotionSeq       uint64
	Error            string
	LastSendError    string
	LoggedIn         bool
	Skin             stage.SkinID
	Scene            stage.SceneState
	Display          stage.DisplayPrefs
	Prefs            AppPrefs
	Toasts           []ToastMessage
	PendingConfirm   *ToolConfirmRequest
	LightboxImage    []byte
	LightboxURL      string
	IncomingCall     *platform.IncomingCall
	MusicState       media.MusicState
	OrderWatch       OrderWatchState
	MCPInitialized   bool
}

// AppController is the unified state & orchestration hub shared by all 29 screens.
type AppController struct {
	mu sync.RWMutex

	API          *cloudapi.Client
	KV           stage.KVStore
	Secrets      SecretStore
	Prefs        *PrefsStore
	Auth         *AuthStore
	Device       *DeviceStore
	Skin         *SkinStore
	Memory       *LocalMemory
	SessionLog   *SessionLog
	StageBus     *stage.Bus
	Tools        *ToolRegistry
	MCPEndpoint  *MCPEndpoint
	Bridge       *platform.NativeBridge
	Duplex       *media.DuplexAudio
	Sfx          *media.SfxPlayer
	Music        *media.MusicPlayer
	Camera       *media.CameraPipeline
	OrderWatcher *OrderWatcher
	Desktop      *DesktopHostHooks

	transport     backend.RealtimeTransport
	transportStop chan struct{}

	version         uint64
	connection      wsclient.ConnectionState
	sessionID       string
	agentID         string
	messages        []ChatMessage
	speaking        bool
	awaitingReply   bool
	recording       bool
	muted           bool
	realtimeCall    bool
	loner           bool
	reviewing       bool
	abortedUntil    time.Time
	level           float64
	emotion         stage.Emotion
	emotionSeq      uint64
	lastError       string
	lastSendError   string
	lastUserAt      time.Time
	turnsSinceRev   int

	awaitTimer      *time.Timer
	lonerTimer      *time.Timer
	idleTimer       *time.Timer

	toastSeq        uint64
	toasts          []ToastMessage
	pendingConfirm  *ToolConfirmRequest
	lightboxBytes   []byte
	lightboxURL     string
	incomingCall      *platform.IncomingCall
	musicState        media.MusicState
	orderWatch        OrderWatchState
	pendingRedeemCode string

	nextSubID       int
	subscribers     map[int]func(AppSnapshot)
	closed          bool
}

// ControllerOptions wires platform/storage dependencies into AppController.
type ControllerOptions struct {
	KV      stage.KVStore
	Secrets SecretStore
	DataDir string
	Bridge  *platform.NativeBridge
	Duplex  *media.DuplexAudio
	Sfx     *media.SfxPlayer
	Music   *media.MusicPlayer
	Camera  *media.CameraPipeline
	Desktop *DesktopHostHooks
}

func NewAppController(opts ControllerOptions) *AppController {
	prefs := NewPrefsStore(opts.KV)
	p := prefs.Get()

	api := cloudapi.NewClient(p.ManagerBaseURL, nil)
	auth := NewAuthStore(api, opts.KV, opts.Secrets)
	device := NewDeviceStore(api, opts.KV)
	skin := NewSkinStore(api, opts.KV)
	mem := NewLocalMemory(opts.DataDir)
	slog := NewSessionLog(opts.DataDir)
	slog.Prune()

	sbus := stage.NewBus(opts.KV)
	sbus.Hydrate()

	tools := NewToolRegistry()
	tools.SetPermissionResolver(prefs.PermissionAllowed)
	mcpEP := NewMCPEndpoint(tools)

	ow := NewOrderWatcher(api, opts.Bridge)

	c := &AppController{
		API:          api,
		KV:           opts.KV,
		Secrets:      opts.Secrets,
		Prefs:        prefs,
		Auth:         auth,
		Device:       device,
		Skin:         skin,
		Memory:       mem,
		SessionLog:   slog,
		StageBus:     sbus,
		Tools:        tools,
		MCPEndpoint:  mcpEP,
		Bridge:       opts.Bridge,
		Duplex:       opts.Duplex,
		Sfx:          opts.Sfx,
		Music:        opts.Music,
		Camera:       opts.Camera,
		OrderWatcher: ow,
		Desktop:      opts.Desktop,
		connection:   wsclient.StateIdle,
		emotion:      stage.EmotionNeutral,
		lastUserAt:   time.Now(),
		subscribers:  map[int]func(AppSnapshot){},
	}

	api.SetHandlers(
		func() {
			// Only surface session-expiry when the user was actually logged in;
			// guest probes hitting auth-gated endpoints should not show "登录已过期".
			if !c.Auth.IsLoggedIn() {
				return
			}
			c.Logout()
			c.Toast("登录已过期，请重新登录", "error")
		},
		func(msg string) {
			c.Toast(msg, "error")
		},
	)

	auth.SetOnChange(func() { c.bump() })
	device.SetOnChange(func() { c.bump() })
	skin.SetOnChange(func(_ stage.SkinID) { c.bump() })
	sbus.OnSceneChange(func(_ stage.SceneState) { c.bump() })
	sbus.OnDisplayChange(func(dp stage.DisplayPrefs) {
		if eng := sbus.Engine(); eng != nil {
			eng.SetAutoBlink(dp.AutoBlink)
			eng.SetBreathing(dp.Breathing)
			if !dp.LipSync {
				eng.CloseMouth()
			}
		}
		c.bump()
	})
	prefs.OnChange(func(next AppPrefs) {
		api.SetBaseURL(next.ManagerBaseURL)
		if opts.Bridge != nil {
			opts.Bridge.SyncStandbyService(next.PersistentNotification)
		}
		c.bump()
	})
	prefs.OnPermissionsChange(func(_ map[string]bool) {
		tools.NotifyChanged()
		c.bump()
	})
	ow.SetCallbacks(
		func(st OrderWatchState) {
			c.mu.Lock()
			c.orderWatch = st
			c.mu.Unlock()
			c.bump()
		},
		func(orderID string) {
			c.Toast("支付已完成，余额已更新", "success")
		},
	)

	tools.SetConfirmResolver(func(tool ToolDefinition, args map[string]any) bool {
		return c.requestToolConfirm(tool, args)
	})

	_ = RegisterAllClientTools(tools, ClientToolsDeps{
		StageBus:    sbus,
		Memory:      mem,
		SessionLog:  slog,
		API:         api,
		Auth:        auth,
		Device:      device,
		MCPEndpoint: mcpEP,
		GetVolume: func() float64 {
			if c.Duplex != nil {
				return c.Duplex.Volume()
			}
			return 1
		},
		SetVolume: func(v float64) {
			if c.Duplex != nil {
				c.Duplex.SetVolume(v)
			}
		},
		Vibrate: func() {
			if c.Bridge != nil {
				c.Bridge.PlayHaptic(c.Prefs.Get().Vibration, 0)
			}
		},
		Dial: func(phone string) error {
			if c.Bridge != nil {
				c.Bridge.OpenURL("tel:"+phone, nil)
			}
			return nil
		},
		CapturePhoto: func() ([]byte, error) {
			if c.Camera != nil {
				if data, ok := c.Camera.CaptureSnapshotJPEG(); ok {
					return data, nil
				}
			}
			return nil, fmt.Errorf("未开启摄像头")
		},
		SyncAlarms: func(ctx context.Context) {
			c.SyncNativeAlarms(ctx)
		},
	})

	if opts.Bridge != nil {
		opts.Bridge.OnIncomingCall(func(call platform.IncomingCall) {
			c.TriggerIncomingCall(call)
		})
	}

	c.hydrateRecentMessages()
	return c
}

// Subscribe registers a listener notified on any state change; returns unsubscribe func.
func (c *AppController) Subscribe(fn func(AppSnapshot)) func() {
	c.mu.Lock()
	c.nextSubID++
	id := c.nextSubID
	c.subscribers[id] = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.subscribers, id)
		c.mu.Unlock()
	}
}

func (c *AppController) Snapshot() AppSnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	msgs := make([]ChatMessage, len(c.messages))
	copy(msgs, c.messages)
	toasts := make([]ToastMessage, len(c.toasts))
	copy(toasts, c.toasts)
	var callCopy *platform.IncomingCall
	if c.incomingCall != nil {
		cp := *c.incomingCall
		callCopy = &cp
	}
	return AppSnapshot{
		Version:        c.version,
		Connection:     c.connection,
		BackendMode:    c.Prefs.Get().BackendMode,
		SessionID:      c.sessionID,
		AgentID:        c.agentID,
		Messages:       msgs,
		Speaking:       c.speaking,
		AwaitingReply:  c.awaitingReply,
		Recording:      c.recording,
		Muted:          c.muted,
		RealtimeCall:   c.realtimeCall,
		Loner:          c.loner,
		Level:          c.level,
		Emotion:        c.emotion,
		EmotionSeq:     c.emotionSeq,
		Error:          c.lastError,
		LastSendError:  c.lastSendError,
		LoggedIn:       c.Auth.IsLoggedIn(),
		Skin:           c.Skin.Current(),
		Scene:          c.StageBus.Scene(),
		Display:        c.StageBus.Display(),
		Prefs:          c.Prefs.Get(),
		Toasts:         toasts,
		PendingConfirm: c.pendingConfirm,
		LightboxImage:  c.lightboxBytes,
		LightboxURL:    c.lightboxURL,
		IncomingCall:   callCopy,
		MusicState:     c.musicState,
		OrderWatch:     c.orderWatch,
		MCPInitialized: c.MCPEndpoint.Initialized(),
	}
}

func (c *AppController) bump() {
	c.mu.Lock()
	c.version++
	subs := make([]func(AppSnapshot), 0, len(c.subscribers))
	for _, fn := range c.subscribers {
		subs = append(subs, fn)
	}
	c.mu.Unlock()

	if len(subs) == 0 {
		return
	}
	snap := c.Snapshot()
	for _, fn := range subs {
		fn(snap)
	}
}

func (c *AppController) hydrateRecentMessages() {
	recent := c.SessionLog.ReadRecent(60, 0, "")
	if len(recent) == 0 {
		return
	}
	c.mu.Lock()
	for i, e := range recent {
		c.messages = append(c.messages, ChatMessage{
			ID:        fmt.Sprintf("log-%d-%d", e.At, i),
			Role:      e.Role,
			Text:      e.Text,
			At:        e.At,
			SessionID: e.SessionID,
		})
	}
	c.mu.Unlock()
}

// ---------------------------------------------------------------- UI Overlay Helpers

func (c *AppController) Toast(text, kind string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if kind == "" {
		kind = "info"
	}
	c.mu.Lock()
	c.toastSeq++
	id := c.toastSeq
	c.toasts = append(c.toasts, ToastMessage{ID: id, Text: text, Kind: kind})
	if len(c.toasts) > 4 {
		c.toasts = c.toasts[len(c.toasts)-4:]
	}
	c.mu.Unlock()
	c.bump()

	time.AfterFunc(3200*time.Millisecond, func() {
		c.DismissToast(id)
	})
}

func (c *AppController) DismissToast(id uint64) {
	c.mu.Lock()
	next := c.toasts[:0]
	for _, t := range c.toasts {
		if t.ID != id {
			next = append(next, t)
		}
	}
	c.toasts = next
	c.mu.Unlock()
	c.bump()
}

func (c *AppController) requestToolConfirm(tool ToolDefinition, args map[string]any) bool {
	raw, _ := json.Marshal(args)
	req := &ToolConfirmRequest{
		ToolName:    tool.Name,
		Description: tool.Description,
		ArgsSummary: string(raw),
		Reply:       make(chan bool, 1),
	}
	c.mu.Lock()
	c.pendingConfirm = req
	c.mu.Unlock()
	c.bump()

	select {
	case allowed := <-req.Reply:
		return allowed
	case <-time.After(60 * time.Second):
		c.ResolveToolConfirm(false)
		return false
	}
}

func (c *AppController) ResolveToolConfirm(allow bool) {
	c.mu.Lock()
	req := c.pendingConfirm
	c.pendingConfirm = nil
	c.mu.Unlock()
	c.bump()
	if req != nil {
		select {
		case req.Reply <- allow:
		default:
		}
	}
}

func (c *AppController) OpenLightbox(imgBytes []byte, imgURL string) {
	c.mu.Lock()
	c.lightboxBytes = imgBytes
	c.lightboxURL = imgURL
	c.mu.Unlock()
	c.bump()
}

func (c *AppController) CloseLightbox() {
	c.mu.Lock()
	c.lightboxBytes = nil
	c.lightboxURL = ""
	c.mu.Unlock()
	c.bump()
}

func (c *AppController) TriggerIncomingCall(call platform.IncomingCall) {
	c.mu.Lock()
	cp := call
	c.incomingCall = &cp
	c.mu.Unlock()
	if c.Sfx != nil {
		if strings.EqualFold(call.Source, "alarm") {
			c.Sfx.PlayAlarmRingtone(c.Prefs.Get().AlarmRingtone)
		} else {
			c.Sfx.PlayCallTone()
		}
	}
	c.bump()
}

func (c *AppController) DismissIncomingCall() {
	c.mu.Lock()
	c.incomingCall = nil
	c.mu.Unlock()
	if c.Sfx != nil {
		c.Sfx.Stop()
	}
	c.bump()
}

func (c *AppController) UpdateMusicState(st media.MusicState) {
	c.mu.Lock()
	c.musicState = st
	c.mu.Unlock()
	c.bump()
}

// ---------------------------------------------------------------- Session Lifecycle & Dual Backend

func (c *AppController) SetLevel(lvl float64) {
	c.mu.Lock()
	c.level = lvl
	c.mu.Unlock()
	if c.StageBus.Display().LipSync {
		if eng := c.StageBus.Engine(); eng != nil {
			eng.DriveMouth(lvl)
		}
	}
	c.bump()
}

func (c *AppController) OnPlaybackEnd() {
	c.mu.Lock()
	c.speaking = false
	c.level = 0
	c.mu.Unlock()
	if eng := c.StageBus.Engine(); eng != nil {
		eng.CloseMouth()
	}
	c.bump()
}

// EnsureSession connects to either CloudWS (when logged in & ModeCloud) or LocalDirect
// (when ModeLocal), matching ChatStore.ensureSession.
func (c *AppController) EnsureSession(ctx context.Context, explicitSessionID string) error {
	p := c.Prefs.Get()

	if p.BackendMode == backend.ModeLocal {
		var mcpCli *mcp.Client
		if c.Desktop != nil {
			mcpCli = c.Desktop.LocalMCPClient
		}
		tr := backend.NewLocalDirectTransport(mcpCli)
		return c.attachAndConnect(ctx, tr, backend.ConnectConfig{
			Mode:       backend.ModeLocal,
			ConfigPath: p.LocalConfigPath,
			ListenMode: c.currentListenMode(),
		})
	}

	if !c.Auth.IsLoggedIn() {
		return nil
	}
	c.Auth.RefreshTokenIfNeeded(ctx)

	agents, err := c.Device.LoadAgents(ctx)
	if err != nil {
		return err
	}
	agentID := c.Device.ActiveAgentID()
	if agentID == "" && len(agents) > 0 {
		agentID = agents[0].ID.String()
		c.Device.SetActiveAgentID(agentID)
	}
	if agentID == "" {
		return fmt.Errorf("当前账号下没有可用角色")
	}

	devID, err := c.Device.EnsureChatDevice(ctx, agentID, c.Auth.UserID())
	if err != nil {
		return err
	}

	c.mu.Lock()
	c.agentID = agentID
	sid := explicitSessionID
	if sid == "" {
		sid = c.sessionID
	}
	c.mu.Unlock()

	tr, err := backend.NewCloudWSTransport()
	if err != nil {
		return err
	}
	var personaPtr *string
	if strings.TrimSpace(p.UserPersona) != "" {
		v := strings.TrimSpace(p.UserPersona)
		personaPtr = &v
	}

	c.MCPEndpoint.Attach(tr.SendMCP, p.RealtimeWSURL)
	if c.Sfx != nil {
		c.Sfx.Play("call-tone.m4a", media.PlayOptions{Loop: true, Volume: 0.35})
	}
	return c.attachAndConnect(ctx, tr, backend.ConnectConfig{
		Mode:         backend.ModeCloud,
		WSURL:        p.RealtimeWSURL,
		DeviceID:     devID,
		ClientID:     c.Device.ClientID(),
		AgentID:      agentID,
		SessionID:    sid,
		Token:        c.Auth.Token(),
		ListenMode:   c.currentListenMode(),
		UplinkFormat: p.UplinkFormat,
		UserPersona:  personaPtr,
	})
}

func (c *AppController) currentListenMode() wsclient.ListenMode {
	c.mu.RLock()
	rt := c.realtimeCall
	c.mu.RUnlock()
	if rt {
		return wsclient.ListenRealtime
	}
	return wsclient.ListenManual
}

func (c *AppController) attachAndConnect(ctx context.Context, tr backend.RealtimeTransport, cfg backend.ConnectConfig) error {
	c.Disconnect()

	stopCh := make(chan struct{})
	c.mu.Lock()
	c.transport = tr
	c.transportStop = stopCh
	c.mu.Unlock()

	go c.eventLoop(tr, stopCh)
	return tr.Connect(ctx, cfg)
}

func (c *AppController) eventLoop(tr backend.RealtimeTransport, stopCh <-chan struct{}) {
	for {
		select {
		case <-stopCh:
			return
		case ev, ok := <-tr.Events():
			if !ok {
				return
			}
			c.handleRealtimeEvent(ev)
		}
	}
}

func (c *AppController) handleRealtimeEvent(ev backend.RealtimeEvent) {
	switch ev.Kind {
	case backend.EventState:
		var disconnectedToast string
		c.mu.Lock()
		c.connection = ev.State
		if ev.State == wsclient.StateConnected && c.Sfx != nil {
			c.Sfx.Stop()
		}
		if ev.State == wsclient.StateClosed || ev.State == wsclient.StateFailed {
			wasWaiting := c.awaitingReply
			c.awaitingReply = false
			c.speaking = false
			c.clearAwaitTimerLocked()
			c.failPendingAssistantLocked()
			if wasWaiting && c.lastSendError == "" {
				disconnectedToast = "连接已断开，未能收到回复，请重试"
				c.lastSendError = disconnectedToast
				if c.lastError == "" {
					c.lastError = disconnectedToast
				}
			}
			if c.Sfx != nil {
				c.Sfx.Stop()
			}
		}
		c.mu.Unlock()
		if disconnectedToast != "" {
			c.Toast(disconnectedToast, "error")
		}
		c.bump()

	case backend.EventReady:
		c.mu.Lock()
		if ev.SessionID != "" {
			c.sessionID = ev.SessionID
		}
		if ev.AgentID != "" {
			c.agentID = ev.AgentID
		}
		c.lastError = ""
		c.lastSendError = ""
		c.mu.Unlock()
		if c.Duplex != nil && ev.AudioParams.SampleRate > 0 {
			c.Duplex.ConfigurePlayback(ev.AudioParams.SampleRate)
		}
		c.scheduleIdleGreeting()
		c.bump()

	case backend.EventSTT:
		if strings.TrimSpace(ev.Text) == "" {
			return
		}
		c.appendMessage("user", ev.Text, false, nil)

	case backend.EventLLM:
		if ev.Emotion != "" {
			c.applyEmotion(ev.Emotion)
		}

	case backend.EventTTS:
		c.handleTTSEvent(ev)

	case backend.EventAudioPCM:
		c.mu.RLock()
		aborted := time.Now().Before(c.abortedUntil) || c.reviewing
		c.mu.RUnlock()
		if aborted || c.Duplex == nil {
			return
		}
		if ev.SampleRate > 0 {
			c.Duplex.ConfigurePlayback(ev.SampleRate)
		}
		c.Duplex.PushPlaybackPCM16(ev.PCM16, c.Duplex.PlaybackVersion())

	case backend.EventMCP:
		go c.MCPEndpoint.Handle(context.Background(), ev.MCPPayload)

	case backend.EventServerError:
		if strings.TrimSpace(ev.Text) != "" {
			log.Printf("amadeus: server realtime error: %s", ev.Text)
		}
		msg := UserFacingError(ev.Text, "realtime")
		c.mu.Lock()
		c.clearAwaitTimerLocked()
		c.awaitingReply = false
		c.speaking = false
		c.reviewing = false
		c.failPendingAssistantLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		if msg != "" {
			c.Toast(msg, "error")
		}
		c.bump()

	case backend.EventError:
		if strings.TrimSpace(ev.Text) != "" {
			log.Printf("amadeus: realtime error (fatal=%v): %s", ev.Fatal, ev.Text)
		}
		msg := UserFacingError(ev.Text, "realtime")
		c.mu.Lock()
		c.lastError = msg
		if ev.Fatal {
			c.clearAwaitTimerLocked()
			c.awaitingReply = false
			c.speaking = false
			c.failPendingAssistantLocked()
			c.lastSendError = msg
		}
		c.mu.Unlock()
		if ev.Fatal && msg != "" {
			c.Toast(msg, "error")
		}
		c.bump()

	case backend.EventGoodbye:
		c.mu.Lock()
		c.clearAwaitTimerLocked()
		c.speaking = false
		c.awaitingReply = false
		c.mu.Unlock()
		c.bump()

	case backend.EventAlarm:
		go c.SyncNativeAlarms(context.Background())
	}
}

func (c *AppController) handleTTSEvent(ev backend.RealtimeEvent) {
	c.mu.Lock()
	if time.Now().Before(c.abortedUntil) || c.reviewing {
		if ev.TTSState == "stop" {
			c.reviewing = false
		}
		c.mu.Unlock()
		return
	}
	switch ev.TTSState {
	case "start":
		c.speaking = true
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
	case "sentence_start":
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		text := strings.TrimSpace(ev.Text)
		if text != "" {
			c.appendOrConcatAssistantLocked(text)
		}
	case "stop":
		c.speaking = false
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.finalizePendingAssistantLocked()
	}
	c.mu.Unlock()

	if ev.Emotion != "" {
		c.applyEmotion(ev.Emotion)
	}
	// 16% subtle gesture chance per sentence (mirrors chat.ts)
	if ev.TTSState == "sentence_start" && mrand.Float64() < 0.16 {
		if eng := c.StageBus.Engine(); eng != nil && !eng.IsSinging() {
			gestures := []string{"think", "shrug", "wink", "beckon"}
			go eng.PlayMotion(gestures[mrand.IntN(len(gestures))])
		}
	}
	c.bump()
}

func (c *AppController) applyEmotion(emo stage.Emotion) {
	c.mu.Lock()
	c.emotion = emo
	c.emotionSeq++
	c.mu.Unlock()
	if eng := c.StageBus.Engine(); eng != nil {
		go func() { _ = eng.ApplyEmotion(emo) }()
	}
	c.bump()
}

func isSendableConnectionState(st wsclient.ConnectionState) bool {
	switch st {
	case wsclient.StateConnected, wsclient.StateConnecting, wsclient.StateHandshaking, wsclient.StateReconnecting:
		return true
	default:
		return false
	}
}

func friendlyRealtimeError(raw string) string {
	return UserFacingError(raw, "realtime")
}

// UserFacingError translates internal/OS/driver English error strings into concise
// Chinese messages for UI display. Callers should log the raw error separately.
func UserFacingError(raw, kind string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		switch kind {
		case "mic":
			return "未检测到可用麦克风，请检查系统麦克风权限或设备"
		case "camera":
			return "摄像头暂不可用，请检查权限或设备连接"
		case "realtime":
			return ""
		default:
			return "操作失败，请稍后重试"
		}
	}
	lower := strings.ToLower(trimmed)

	// 1. Local config file errors
	if strings.Contains(lower, "read local config") ||
		(strings.Contains(lower, "config.json") && (strings.Contains(lower, "no such file") || strings.Contains(lower, "cannot find") || strings.Contains(lower, "does not exist"))) {
		return "未找到本地直连配置文件（可在设置页填写路径或使用默认 ~/.amadeus/config.json）"
	}
	if strings.Contains(lower, "local session not connected") {
		return "本地直连会话未建立，请检查本地配置文件后重试"
	}

	// 2. Microphone / audio device errors
	if kind == "mic" ||
		strings.Contains(lower, "snd_pcm") ||
		strings.Contains(lower, "microphone:") ||
		strings.Contains(lower, "duplex audio closed") ||
		strings.Contains(lower, "no input device") ||
		strings.Contains(lower, "audio capture") {
		if strings.Contains(lower, "permission") || strings.Contains(lower, "denied") || strings.Contains(lower, "not authorized") {
			return "未获得麦克风权限，请在系统设置中开启麦克风权限"
		}
		return "未检测到可用麦克风，请检查系统麦克风权限或设备"
	}

	// 3. Camera errors
	if kind == "camera" ||
		strings.Contains(lower, "v4l2") ||
		strings.Contains(lower, "avcapture") ||
		strings.Contains(lower, "camera:") {
		if strings.Contains(lower, "permission") || strings.Contains(lower, "denied") || strings.Contains(lower, "not authorized") {
			return "未获得摄像头权限，请在系统设置中开启摄像头权限"
		}
		if hasChineseRune(trimmed) && !looksTechnicalError(lower) {
			return trimmed
		}
		return "摄像头暂不可用，请检查权限或设备连接"
	}

	// 4. Generic filesystem / network / transport errors
	if strings.Contains(lower, "no such file or directory") || strings.Contains(lower, "cannot find the file") {
		return "所需本地文件不存在或无法读取，请检查配置"
	}
	if strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "i/o timeout") ||
		strings.Contains(lower, "context deadline exceeded") ||
		strings.Contains(lower, "dial tcp") ||
		strings.Contains(lower, "websocket:") ||
		strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "unexpected eof") {
		return "网络连接异常，请检查网络或服务地址后重试"
	}

	// 5. Preserve clean Chinese business messages (e.g. from backend)
	if hasChineseRune(trimmed) && !looksTechnicalError(lower) {
		return trimmed
	}

	switch kind {
	case "mic":
		return "未检测到可用麦克风，请检查系统麦克风权限或设备"
	case "camera":
		return "摄像头暂不可用，请检查权限或设备连接"
	case "realtime":
		return "实时服务连接失败，请稍后重试"
	default:
		return "操作失败，请稍后重试"
	}
}

func hasChineseRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func looksTechnicalError(lower string) bool {
	for _, tok := range []string{
		"open /", "stat /", "snd_pcm", "no such file", "failed (-", "errno",
		"read local config", "microphone:", "dial tcp", "eof", "runtime error",
	} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

// SetPendingRedeemCode stores a redeem code entered before login so CreditsScreen can
// resume redemption once the user finishes signing in.
func (c *AppController) SetPendingRedeemCode(code string) {
	c.mu.Lock()
	c.pendingRedeemCode = strings.TrimSpace(code)
	c.mu.Unlock()
}

// PendingRedeemCode returns the currently queued pre-login redeem code without clearing it.
func (c *AppController) PendingRedeemCode() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.pendingRedeemCode
}

// ConsumePendingRedeemCode returns and clears the queued pre-login redeem code.
func (c *AppController) ConsumePendingRedeemCode() string {
	c.mu.Lock()
	code := c.pendingRedeemCode
	c.pendingRedeemCode = ""
	c.mu.Unlock()
	return code
}

// PermissionsSeen reports whether the user has already passed the first-run permissions screen.
func (c *AppController) PermissionsSeen() bool {
	if c == nil || c.KV == nil {
		return false
	}
	v, ok := c.KV.GetString(permissionsSeenKey)
	return ok && strings.TrimSpace(v) != ""
}

// MarkPermissionsSeen records that the user has seen the permissions screen.
func (c *AppController) MarkPermissionsSeen() {
	if c == nil || c.KV == nil {
		return
	}
	c.KV.SetString(permissionsSeenKey, "1")
}

// ---------------------------------------------------------------- Messaging, Voice, Regenerate, Guest Mode

func (c *AppController) SendText(text string, suppressTTS bool) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}

	// 1. Local zero-cost nullpo easter egg (works offline & in guest mode!)
	if IsNullpo(trimmed) {
		c.mu.Lock()
		c.lastSendError = ""
		c.mu.Unlock()
		c.appendMessage("user", trimmed, false, nil)
		egg := TriggerNullpo(c.KV)
		c.appendMessage("assistant", egg.Text, false, nil)
		c.applyEmotion(egg.Emotion)
		if c.Sfx != nil {
			c.Sfx.Play(egg.File, media.PlayOptions{Volume: 1})
		}
		return nil
	}

	p := c.Prefs.Get()

	// 2. Guest mode (unauthenticated in Cloud mode): surface clear error and never silently hang.
	if p.BackendMode == backend.ModeCloud && !c.Auth.IsLoggedIn() {
		msg := "请先登录账号后再发送消息（或切换本地直连模式）"
		c.mu.Lock()
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.appendMessage("user", trimmed, false, nil)
		c.Toast(msg, "error")
		c.bump()
		return fmt.Errorf("%s", msg)
	}

	c.mu.Lock()
	tr := c.transport
	conn := c.connection
	if tr == nil || !isSendableConnectionState(conn) {
		msg := "实时服务未连接，请检查网络或重新连接后重试"
		if p.BackendMode == backend.ModeLocal {
			msg = "本地直连未连接，请检查本地配置文件路径后重试"
		}
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.appendMessage("user", trimmed, false, nil)
		c.Toast(msg, "error")
		c.bump()
		return fmt.Errorf("transport not connected (%s)", conn)
	}
	c.lastUserAt = time.Now()
	c.lastError = ""
	c.lastSendError = ""
	c.awaitingReply = true
	c.abortedUntil = time.Time{}
	c.turnsSinceRev++
	needReview := p.SelfReview && c.turnsSinceRev >= selfReviewTurns
	if needReview {
		c.turnsSinceRev = 0
	}
	c.armAwaitTimerLocked()
	c.mu.Unlock()

	c.appendMessage("user", trimmed, false, nil)

	diary := c.buildDiaryContext()
	var personaPtr *string
	if strings.TrimSpace(p.UserPersona) != "" {
		v := strings.TrimSpace(p.UserPersona)
		personaPtr = &v
	}
	err := tr.SendText(backend.TextTurn{
		Text:         trimmed,
		SuppressTTS:  suppressTTS,
		AgentID:      c.Device.ActiveAgentID(),
		UserPersona:  personaPtr,
		DiaryContext: diary,
	})
	if err != nil {
		msg := friendlyRealtimeError(err.Error())
		if msg == "" {
			msg = "发送失败，请重试"
		}
		c.mu.Lock()
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.Toast(msg, "error")
		c.bump()
		return err
	}
	c.scheduleIdleGreeting()
	if needReview {
		go c.triggerSilentSelfReview()
	}
	return nil
}

func (c *AppController) SendImage(jpegBytes []byte, prompt string, suppressTTS bool) error {
	if len(jpegBytes) == 0 {
		return nil
	}
	p := c.Prefs.Get()
	if p.BackendMode == backend.ModeCloud && !c.Auth.IsLoggedIn() {
		msg := "请先登录账号后再发送图片"
		c.mu.Lock()
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.Toast(msg, "error")
		c.bump()
		return fmt.Errorf("%s", msg)
	}

	c.mu.Lock()
	tr := c.transport
	conn := c.connection
	if tr == nil || !isSendableConnectionState(conn) {
		msg := "实时服务未连接，无法发送图片"
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.Toast(msg, "error")
		c.bump()
		return fmt.Errorf("transport not connected")
	}
	c.lastError = ""
	c.lastSendError = ""
	c.awaitingReply = true
	c.abortedUntil = time.Time{}
	c.armAwaitTimerLocked()
	c.mu.Unlock()

	label := strings.TrimSpace(prompt)
	if label == "" {
		label = "[图片]"
	}
	c.appendMessage("user", label, false, jpegBytes)
	err := tr.SendImage(backend.ImageTurn{
		JPEG:        jpegBytes,
		Format:      "jpeg",
		Text:        strings.TrimSpace(prompt),
		SuppressTTS: suppressTTS,
	})
	if err != nil {
		msg := friendlyRealtimeError(err.Error())
		c.mu.Lock()
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.Toast(msg, "error")
		c.bump()
	}
	return err
}

// RegenerateLast uses cyber-spirit-server's native type:"regenerate" protocol.
func (c *AppController) RegenerateLast(suppressTTS bool) error {
	c.mu.Lock()
	tr := c.transport
	conn := c.connection
	if tr == nil || !isSendableConnectionState(conn) {
		msg := "实时服务未连接，无法重新生成"
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.Toast(msg, "error")
		c.bump()
		return fmt.Errorf("transport not connected")
	}
	var lastAssistAt int64
	var msgID string
	for i := len(c.messages) - 1; i >= 0; i-- {
		if c.messages[i].Role == "assistant" {
			lastAssistAt = c.messages[i].At
			msgID = c.messages[i].ServerID
			c.messages = append(c.messages[:i], c.messages[i+1:]...)
			break
		}
	}
	c.lastError = ""
	c.lastSendError = ""
	c.awaitingReply = true
	c.armAwaitTimerLocked()
	c.mu.Unlock()

	if lastAssistAt > 0 {
		c.SessionLog.MarkAssistantReplaced(lastAssistAt)
	}
	c.bump()
	err := tr.SendRegenerate(backend.RegenerateTurn{
		MessageID:   msgID,
		SuppressTTS: suppressTTS,
	})
	if err != nil {
		msg := friendlyRealtimeError(err.Error())
		c.mu.Lock()
		c.awaitingReply = false
		c.clearAwaitTimerLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.Toast(msg, "error")
		c.bump()
	}
	return err
}

// Abort interrupts active speech/generation and opens the 2.5s silence drop window.
func (c *AppController) Abort(reason string) {
	c.mu.Lock()
	tr := c.transport
	c.speaking = false
	c.awaitingReply = false
	c.abortedUntil = time.Now().Add(abortSilenceWindow)
	c.clearAwaitTimerLocked()
	c.finalizePendingAssistantLocked()
	c.mu.Unlock()

	if c.Duplex != nil {
		c.Duplex.StopPlayback()
	}
	if eng := c.StageBus.Engine(); eng != nil {
		eng.CloseMouth()
	}
	if tr != nil {
		_ = tr.SendAbort(reason)
	}
	c.bump()
}

// StartVoiceRecording starts push-to-talk or full-duplex realtime call capture.
func (c *AppController) StartVoiceRecording(realtime bool) error {
	c.mu.Lock()
	c.realtimeCall = realtime
	c.recording = true
	c.muted = false
	tr := c.transport
	c.mu.Unlock()

	if c.Bridge != nil {
		c.Bridge.SetKeepAwake(true)
		if c.Prefs.Get().KeepAlive {
			c.Bridge.ActivateBackgroundCapture()
		}
	}
	if c.Duplex != nil {
		if err := c.Duplex.StartCapture(realtime); err != nil {
			log.Printf("amadeus: StartVoiceRecording capture failed: %v", err)
			c.mu.Lock()
			c.recording = false
			c.mu.Unlock()
			c.Toast(UserFacingError(err.Error(), "mic"), "error")
			c.bump()
			return err
		}
	}
	if tr != nil {
		mode := wsclient.ListenManual
		if realtime {
			mode = wsclient.ListenRealtime
		}
		tr.SetListenMode(mode)
		_ = tr.SendListen("start", mode, nil)
	}
	c.bump()
	return nil
}

func (c *AppController) StopVoiceRecording() {
	c.mu.Lock()
	wasRecording := c.recording
	tr := c.transport
	c.recording = false
	c.realtimeCall = false
	c.muted = false
	c.mu.Unlock()

	if !wasRecording {
		return
	}
	if c.Duplex != nil {
		c.Duplex.StopCapture()
	}
	if c.Bridge != nil {
		c.Bridge.DeactivateBackgroundCapture()
		c.Bridge.SetKeepAwake(false)
	}
	if tr != nil {
		_ = tr.FlushAudioSilence()
		_ = tr.SendListen("stop", wsclient.ListenManual, nil)
	}
	c.bump()
}

func (c *AppController) SetMuted(muted bool) {
	c.mu.Lock()
	c.muted = muted
	c.mu.Unlock()
	if c.Duplex != nil {
		c.Duplex.SetMuted(muted)
	}
	c.bump()
}

// SendCapturedPCM16 feeds 16kHz mono PCM16 frames from DuplexAudio to the active transport.
func (c *AppController) SendCapturedPCM16(samples []int16) {
	c.mu.RLock()
	rec := c.recording
	muted := c.muted
	tr := c.transport
	c.mu.RUnlock()
	if !rec || muted || tr == nil || len(samples) == 0 {
		return
	}
	_ = tr.SendAudioPCM16(samples)
}

// SendVideoControl notifies the active realtime transport of camera start/stop when connected.
func (c *AppController) SendVideoControl(action string) error {
	if action == "" {
		return nil
	}
	c.mu.RLock()
	tr := c.transport
	connected := c.connection == wsclient.StateConnected
	c.mu.RUnlock()
	if !connected || tr == nil {
		return nil
	}
	return tr.SendVideoControl(action)
}

// SendVideoFrame forwards a JPEG camera frame to the active realtime transport when connected.
// Frames arriving while disconnected are silently dropped (never queued or logged in a loop).
func (c *AppController) SendVideoFrame(index int, tsMS int64, jpeg []byte) error {
	if len(jpeg) == 0 {
		return nil
	}
	c.mu.RLock()
	tr := c.transport
	connected := c.connection == wsclient.StateConnected
	c.mu.RUnlock()
	if !connected || tr == nil {
		return nil
	}
	return tr.SendVideoFrame(index, tsMS, jpeg)
}

func (c *AppController) ToggleLonerMode() {
	c.mu.Lock()
	c.loner = !c.loner
	on := c.loner
	if c.lonerTimer != nil {
		c.lonerTimer.Stop()
		c.lonerTimer = nil
	}
	if on {
		c.scheduleLonerLocked()
	}
	c.mu.Unlock()
	if on {
		c.Toast("已进入独处陪伴模式", "info")
	} else {
		c.Toast("已退出独处陪伴模式", "info")
	}
	c.bump()
}

func (c *AppController) scheduleLonerLocked() {
	delay := time.Duration(45+mrand.IntN(45)) * time.Second
	c.lonerTimer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		if !c.loner || c.closed {
			c.mu.Unlock()
			return
		}
		tr := c.transport
		c.scheduleLonerLocked()
		c.mu.Unlock()
		if tr != nil && c.Prefs.Get().SelfTalk {
			_ = tr.SendText(backend.TextTurn{
				Text:   "（独处陪伴模式：请自然地自言自语一句，简短随性）",
				Silent: true,
			})
		}
	})
}

func (c *AppController) scheduleIdleGreeting() {
	c.mu.Lock()
	if c.idleTimer != nil {
		c.idleTimer.Stop()
	}
	c.idleTimer = time.AfterFunc(idleGreetingAfter, func() {
		p := c.Prefs.Get()
		if !p.IdleGreeting || IsInDndPeriod(p, time.Now()) {
			return
		}
		c.mu.RLock()
		tr := c.transport
		idle := time.Since(c.lastUserAt) >= idleGreetingAfter
		c.mu.RUnlock()
		if tr != nil && idle {
			_ = tr.SendText(backend.TextTurn{
				Text:   "（用户已经很久没说话了，请自然地主动搭一句话）",
				Silent: true,
			})
		}
	})
	c.mu.Unlock()
}

func (c *AppController) triggerSilentSelfReview() {
	c.mu.Lock()
	tr := c.transport
	if tr == nil || c.speaking {
		c.mu.Unlock()
		return
	}
	c.reviewing = true
	c.mu.Unlock()

	_ = tr.SendText(backend.TextTurn{
		Text:        "（内部静默整理：回顾刚才对话，如有值得记住的偏好或约定，请调用 self.memory.add/replace 记下，不要向用户输出任何长篇回复）",
		Silent:      true,
		SuppressTTS: true,
	})
}

// PlayGuestGreeting plays one of the 4 randomized local Kurisu greetings for guest mode.
func (c *AppController) PlayGuestGreeting() {
	line := PickGuestGreeting(nil)
	c.appendMessage("assistant", line.Text, false, nil)
	c.applyEmotion(line.Emotion)
	if c.Sfx != nil {
		c.Sfx.Play(line.File, media.PlayOptions{Volume: 1})
	}
}

func (c *AppController) ClearChat() {
	c.mu.Lock()
	c.messages = nil
	c.lastSendError = ""
	c.mu.Unlock()
	c.SessionLog.Clear()
	c.bump()
}

func (c *AppController) NewSession(ctx context.Context) error {
	c.mu.Lock()
	c.sessionID = ""
	c.messages = nil
	c.mu.Unlock()
	c.bump()
	return c.EnsureSession(ctx, "")
}

func (c *AppController) OpenSession(ctx context.Context, sessionID string, msgs []ChatMessage) error {
	c.mu.Lock()
	c.sessionID = sessionID
	c.messages = append([]ChatMessage(nil), msgs...)
	c.mu.Unlock()
	c.bump()
	return c.EnsureSession(ctx, sessionID)
}

func (c *AppController) SyncNativeAlarms(ctx context.Context) {
	if c.Bridge == nil || c.API == nil || !c.Auth.IsLoggedIn() {
		return
	}
	list, err := c.API.AlarmsByDevice(ctx, c.Device.VirtualMAC())
	if err != nil {
		return
	}
	native := make([]platform.NativeAlarm, 0, len(list))
	for _, a := range list {
		msg := strings.TrimSpace(a.Message)
		if msg == "" {
			msg = "到点了。"
		}
		native = append(native, platform.NativeAlarm{
			ID:         a.ID.String(),
			Hour:       a.Hour,
			Minute:     a.Minute,
			RepeatDays: a.RepeatDays,
			Message:    msg,
			Enabled:    a.IsEnabled(),
		})
	}
	c.Bridge.SyncAlarms(native, nil)
}

func (c *AppController) Disconnect() {
	c.mu.Lock()
	tr := c.transport
	stopCh := c.transportStop
	c.transport = nil
	c.transportStop = nil
	c.speaking = false
	c.awaitingReply = false
	c.recording = false
	c.clearAwaitTimerLocked()
	c.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	c.MCPEndpoint.Detach()
	if tr != nil {
		_ = tr.Disconnect()
	}
	if c.Duplex != nil {
		c.Duplex.StopCapture()
		c.Duplex.StopPlayback()
	}
	c.bump()
}

func (c *AppController) Logout() {
	c.Disconnect()
	c.Auth.Logout()
	c.mu.Lock()
	c.messages = nil
	c.sessionID = ""
	c.agentID = ""
	c.turnsSinceRev = 0
	c.mu.Unlock()
	c.bump()
}

func (c *AppController) Close() {
	c.mu.Lock()
	c.closed = true
	if c.lonerTimer != nil {
		c.lonerTimer.Stop()
	}
	if c.idleTimer != nil {
		c.idleTimer.Stop()
	}
	c.mu.Unlock()
	c.Disconnect()
	c.OrderWatcher.Stop()
	c.StageBus.StopAutoTick()
	if c.Music != nil {
		c.Music.Stop()
	}
	if c.Sfx != nil {
		c.Sfx.Stop()
	}
	if c.Camera != nil {
		c.Camera.Stop()
	}
	if c.Duplex != nil {
		c.Duplex.Close()
	}
}

// ---------------------------------------------------------------- Internal Helpers

func (c *AppController) appendMessage(role, text string, pending bool, imgBytes []byte) {
	now := time.Now().UnixMilli()
	c.mu.Lock()
	if n := len(c.messages); n > 0 && now <= c.messages[n-1].At {
		now = c.messages[n-1].At + 1
	}
	msg := ChatMessage{
		ID:        uuid.NewString(),
		Role:      role,
		Text:      text,
		At:        now,
		SessionID: c.sessionID,
		ImageData: imgBytes,
		Pending:   pending,
	}
	c.messages = append(c.messages, msg)
	if len(c.messages) > maxChatMessages {
		c.messages = c.messages[len(c.messages)-maxChatMessages:]
	}
	sid := c.sessionID
	c.mu.Unlock()

	if !pending {
		c.SessionLog.LogMessage(SessionLogEntry{
			At:        now,
			Role:      role,
			Text:      text,
			SessionID: sid,
		})
	}
	c.bump()
}

func (c *AppController) appendOrConcatAssistantLocked(sentence string) {
	if n := len(c.messages); n > 0 && c.messages[n-1].Role == "assistant" && c.messages[n-1].Pending {
		if !strings.HasSuffix(c.messages[n-1].Text, sentence) {
			c.messages[n-1].Text += sentence
		}
		return
	}
	now := time.Now().UnixMilli()
	if n := len(c.messages); n > 0 && now <= c.messages[n-1].At {
		now = c.messages[n-1].At + 1
	}
	c.messages = append(c.messages, ChatMessage{
		ID:        uuid.NewString(),
		Role:      "assistant",
		Text:      sentence,
		At:        now,
		SessionID: c.sessionID,
		Pending:   true,
	})
	if len(c.messages) > maxChatMessages {
		c.messages = c.messages[len(c.messages)-maxChatMessages:]
	}
}

func (c *AppController) finalizePendingAssistantLocked() {
	if n := len(c.messages); n > 0 && c.messages[n-1].Role == "assistant" && c.messages[n-1].Pending {
		c.messages[n-1].Pending = false
		msg := c.messages[n-1]
		go c.SessionLog.LogMessage(SessionLogEntry{
			At:        msg.At,
			Role:      "assistant",
			Text:      msg.Text,
			SessionID: msg.SessionID,
		})
	}
}

func (c *AppController) failPendingAssistantLocked() {
	if n := len(c.messages); n > 0 && c.messages[n-1].Role == "assistant" && c.messages[n-1].Pending {
		c.messages[n-1].Pending = false
		c.messages[n-1].Failed = true
	}
}

func (c *AppController) armAwaitTimerLocked() {
	c.clearAwaitTimerLocked()
	c.awaitTimer = time.AfterFunc(awaitingReplyFuse, func() {
		msg := "等待回复超时，请检查网络后重试"
		c.mu.Lock()
		if !c.awaitingReply {
			c.mu.Unlock()
			return
		}
		c.awaitingReply = false
		c.awaitTimer = nil
		c.failPendingAssistantLocked()
		c.lastError = msg
		c.lastSendError = msg
		c.mu.Unlock()
		c.Toast(msg, "error")
		c.bump()
	})
}

func (c *AppController) clearAwaitTimerLocked() {
	if c.awaitTimer != nil {
		c.awaitTimer.Stop()
		c.awaitTimer = nil
	}
}

func (c *AppController) clearAwaitTimer() {
	c.mu.Lock()
	c.clearAwaitTimerLocked()
	c.mu.Unlock()
}

func (c *AppController) buildDiaryContext() json.RawMessage {
	var entries []wsclient.DiaryEntry
	now := time.Now().UnixMilli()

	if u := c.Auth.User(); u != nil {
		name := strings.TrimSpace(u.Nickname)
		if name == "" {
			name = u.Username
		}
		if name != "" {
			entries = append(entries, wsclient.DiaryEntry{
				ID:        "current-user",
				Title:     "当前用户",
				Content:   fmt.Sprintf("用户称呼：%s", name),
				CreatedAt: now,
			})
		}
	}
	if memText := c.Memory.Render(); memText != "" {
		entries = append(entries, wsclient.DiaryEntry{
			ID:        "local-memory",
			Title:     "本机长期记忆",
			Content:   memText,
			CreatedAt: now,
		})
	}
	if len(entries) == 0 {
		return nil
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return nil
	}
	return raw
}
