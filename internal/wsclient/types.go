package wsclient

import (
	"encoding/json"

	"github.com/ai-poet/amadeus-system-new/internal/stage"
)

// ListenMode selects the voice capture mode negotiated in hello / listen.
type ListenMode string

const (
	ListenAuto     ListenMode = "auto"
	ListenManual   ListenMode = "manual"
	ListenRealtime ListenMode = "realtime"
)

// AudioParams mirrors cyber-spirit-server's data/audio.AudioFormat.
// cyber-spirit-server natively accepts both "opus" and "pcm" (16kHz mono) on uplink.
type AudioParams struct {
	Format        string `json:"format"`
	SampleRate    int    `json:"sample_rate"`
	Channels      int    `json:"channels"`
	FrameDuration int    `json:"frame_duration"`
}

var DefaultAudioParams = AudioParams{
	Format:        "opus",
	SampleRate:    16000,
	Channels:      1,
	FrameDuration: 60,
}

// ClientLocation carries approximate coordinates for server-side weather context.
type ClientLocation struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// DiaryEntry is one system-prompt overlay item passed in ClientText.DiaryContext.
type DiaryEntry struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	CreatedAt int64  `json:"createdAt"`
}

// ClientHello is the initial handshake frame sent on WebSocket open.
type ClientHello struct {
	Type        string          `json:"type"`
	DeviceID    string          `json:"device_id"`
	ClientType  string          `json:"client_type"`
	Transport   string          `json:"transport"`
	Version     int             `json:"version"`
	SessionID   string          `json:"session_id"`
	AgentID     string          `json:"agent_id,omitempty"`
	AgentIDAlt  string          `json:"agentId,omitempty"`
	ListenMode  ListenMode      `json:"listen_mode"`
	Features    map[string]bool `json:"features"`
	AudioParams AudioParams     `json:"audio_params"`
	Location    *ClientLocation `json:"location,omitempty"`
	UserPersona *string         `json:"user_persona,omitempty"`
}

// ClientListen starts/stops/detects microphone capture.
// UserPersona is *string: nil preserves server cache; "" explicitly clears it.
type ClientListen struct {
	Type        string     `json:"type"`
	State       string     `json:"state"` // start | stop | detect
	Mode        ListenMode `json:"mode,omitempty"`
	Text        string     `json:"text,omitempty"`
	UserPersona *string    `json:"user_persona,omitempty"`
}

// ClientAbort interrupts the active turn.
type ClientAbort struct {
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
}

// ClientText sends a text turn (with optional silent / suppress_tts / diary_context / user_persona).
type ClientText struct {
	Type         string          `json:"type"`
	Text         string          `json:"text"`
	Stage        string          `json:"stage,omitempty"`
	Silent       bool            `json:"silent,omitempty"`
	SuppressTTS  bool            `json:"suppress_tts,omitempty"`
	AgentID      string          `json:"agent_id,omitempty"`
	UserPersona  *string         `json:"user_persona,omitempty"`
	DiaryContext json.RawMessage `json:"diary_context,omitempty"`
}

// ClientRegenerate aligns with cyber-spirit-server's HandleRegenerateMessage.
type ClientRegenerate struct {
	Type        string  `json:"type"`
	MessageID   string  `json:"message_id,omitempty"`
	SuppressTTS bool    `json:"suppress_tts,omitempty"`
	UserPersona *string `json:"user_persona,omitempty"`
}

// ClientImage sends a multimodal image turn.
type ClientImage struct {
	Type        string `json:"type"`
	ImageData   string `json:"image_data,omitempty"`
	ImageURL    string `json:"image_url,omitempty"`
	ImageFormat string `json:"image_format,omitempty"`
	Text        string `json:"text,omitempty"`
	SuppressTTS bool   `json:"suppress_tts,omitempty"`
}

// ClientVideoControl signals video call start/stop (controls server-side camera tool filter).
type ClientVideoControl struct {
	Type   string `json:"type"`
	Action string `json:"action,omitempty"`
	State  string `json:"state,omitempty"`
}

// ClientVideoFrame uploads a periodic JPEG frame during video calls.
type ClientVideoFrame struct {
	Type       string `json:"type"`
	FrameIndex int    `json:"frame_index"`
	Timestamp  int64  `json:"timestamp"`
	Image      string `json:"image"`
}

// ClientScreenState reports screen on/off & wake word requirement.
type ClientScreenState struct {
	Type           string          `json:"type"`
	State          string          `json:"state"`
	WakeWordNeeded *bool           `json:"wake_word_needed,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
}

// ClientPresence reports online/offline presence.
type ClientPresence struct {
	Type   string `json:"type"`
	Status string `json:"status"`
}

// ClientMCP wraps a JSON-RPC payload sent back to cyber-spirit-server.
type ClientMCP struct {
	Type    string `json:"type"`
	Payload any    `json:"payload"`
}

// ServerMessage captures all server -> client frames from cyber-spirit-server.
type ServerMessage struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"session_id,omitempty"`
	AgentID     string          `json:"agent_id,omitempty"`
	AgentIDAlt  string          `json:"agentId,omitempty"`
	Version     int             `json:"version,omitempty"`
	Transport   string          `json:"transport,omitempty"`
	AudioParams *AudioParams    `json:"audio_params,omitempty"`
	State       string          `json:"state,omitempty"`
	Status      string          `json:"status,omitempty"`
	Text        string          `json:"text,omitempty"`
	Emotion     stage.Emotion   `json:"emotion,omitempty"`
	Code        string          `json:"code,omitempty"`
	Action      string          `json:"action,omitempty"`
	Message     string          `json:"message,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Alarms      json.RawMessage `json:"alarms,omitempty"`
	Commands    json.RawMessage `json:"commands,omitempty"`
}

// EffectiveAgentID returns agent_id or agentId.
func (m ServerMessage) EffectiveAgentID() string {
	if m.AgentID != "" {
		return m.AgentID
	}
	return m.AgentIDAlt
}

// JSONRPCMessage is a JSON-RPC 2.0 frame inside a type:"mcp" envelope.
type JSONRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (m JSONRPCMessage) IsRequest() bool {
	return m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null"
}

func (m JSONRPCMessage) IsNotification() bool {
	return m.Method != "" && (len(m.ID) == 0 || string(m.ID) == "null")
}

// VisionCapability is injected by cyber-spirit-server inside MCP initialize capabilities.vision.
type VisionCapability struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// ConnectionState tracks the WS lifecycle.
type ConnectionState string

const (
	StateIdle         ConnectionState = "idle"
	StateConnecting   ConnectionState = "connecting"
	StateHandshaking  ConnectionState = "handshaking"
	StateConnected    ConnectionState = "connected"
	StateReconnecting ConnectionState = "reconnecting"
	StateClosed       ConnectionState = "closed"
	StateFailed       ConnectionState = "failed"
)
