package backend

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// BackendMode selects cloud Xiaozhi WebSocket or in-process local core/session.
type BackendMode string

const (
	ModeCloud BackendMode = "cloud"
	ModeLocal BackendMode = "local"
)

// ConnectConfig carries connection credentials for either Cloud or LocalDirect mode.
type ConnectConfig struct {
	Mode         BackendMode
	WSURL        string
	DeviceID     string
	ClientID     string
	AgentID      string
	SessionID    string
	Token        string
	ListenMode   wsclient.ListenMode
	UplinkFormat string // "opus" or "pcm"
	Location     *wsclient.ClientLocation
	UserPersona  *string
	ConfigPath   string // Local mode ~/.amadeus/config.json override
}

// TextTurn describes a user text message.
type TextTurn struct {
	Text         string
	SuppressTTS  bool
	Silent       bool
	AgentID      string
	UserPersona  *string
	DiaryContext json.RawMessage
	QueueTTL     time.Duration
}

// RegenerateTurn requests regeneration of a previous assistant turn.
type RegenerateTurn struct {
	MessageID   string
	SuppressTTS bool
	UserPersona *string
	QueueTTL    time.Duration
}

// ImageTurn describes a user multimodal image turn.
type ImageTurn struct {
	JPEG        []byte
	Format      string
	Text        string
	SuppressTTS bool
}

// EventKind identifies normalized realtime events emitted by both backends.
type EventKind string

const (
	EventState       EventKind = "state"
	EventReady       EventKind = "ready"
	EventSTT         EventKind = "stt"
	EventLLM         EventKind = "llm"
	EventTTS         EventKind = "tts"
	EventAudioPCM    EventKind = "audio_pcm"
	EventServerError EventKind = "server_error"
	EventGoodbye     EventKind = "goodbye"
	EventAlarm       EventKind = "alarm"
	EventMCP         EventKind = "mcp"
	EventError       EventKind = "error"
)

// RealtimeEvent is the single event type consumed by internal/appstate.ChatController
// regardless of whether CloudWSTransport or LocalDirectTransport is active.
type RealtimeEvent struct {
	Kind        EventKind
	State       wsclient.ConnectionState
	SessionID   string
	AgentID     string
	AudioParams wsclient.AudioParams
	TTSState    string // start | sentence_start | sentence_end | stop
	Text        string
	Emotion     stage.Emotion
	PCM16       []int16
	SampleRate  int
	ErrorCode   string
	Fatal       bool
	MCPPayload  wsclient.JSONRPCMessage
	RawAlarms   json.RawMessage
}

// RealtimeTransport abstracts Cloud WS (Opus + JSON-RPC MCP) and Local Direct (core/session raw PCM).
type RealtimeTransport interface {
	Mode() BackendMode
	Connect(ctx context.Context, cfg ConnectConfig) error
	Disconnect() error
	ReconnectNow() error
	SetListenMode(mode wsclient.ListenMode)
	SendListen(state string, mode wsclient.ListenMode, userPersona *string) error
	SendText(turn TextTurn) error
	SendRegenerate(turn RegenerateTurn) error
	SendImage(turn ImageTurn) error
	SendAudioPCM16(samples []int16) error
	FlushAudioSilence() error
	SendAbort(reason string) error
	SendVideoControl(action string) error
	SendVideoFrame(index int, tsMS int64, jpeg []byte) error
	SendScreenState(state string, payload json.RawMessage) error
	SendPresence(status string) error
	SendMCP(payload any) error
	Events() <-chan RealtimeEvent
}
