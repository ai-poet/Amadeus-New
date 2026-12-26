package backend

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sync"

	"github.com/ai-poet/amadeus-system-new/core/opus"
	"github.com/ai-poet/amadeus-system-new/internal/media"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// CloudWSTransport implements RealtimeTransport over cyber-spirit-server's
// /xiaozhi/v1 WebSocket protocol using pure-Go Opus (or raw PCM uplink fallback).
type CloudWSTransport struct {
	mu           sync.Mutex
	ws           *wsclient.Manager
	codec        *media.OpusPipeline
	uplinkFormat string
	events       chan RealtimeEvent
}

func NewCloudWSTransport() (*CloudWSTransport, error) {
	codec, err := media.NewOpusPipeline()
	if err != nil {
		return nil, err
	}
	t := &CloudWSTransport{
		codec:        codec,
		uplinkFormat: "opus",
		events:       make(chan RealtimeEvent, 256),
	}
	t.ws = wsclient.NewManager(wsclient.Callbacks{
		OnState: func(s wsclient.ConnectionState) {
			t.emit(RealtimeEvent{Kind: EventState, State: s})
		},
		OnReady: func(info wsclient.ReadyInfo) {
			_ = t.codec.ConfigureDecoder(info.AudioParams.SampleRate)
			t.emit(RealtimeEvent{
				Kind:        EventReady,
				SessionID:   info.SessionID,
				AgentID:     info.AgentID,
				AudioParams: info.AudioParams,
			})
		},
		OnMessage: func(m wsclient.ServerMessage) {
			t.handleServerMessage(m)
		},
		OnAudio: func(frame []byte) {
			pcm, rate, err := t.codec.DecodePacket(frame)
			if err != nil || len(pcm) == 0 {
				return
			}
			t.emit(RealtimeEvent{
				Kind:       EventAudioPCM,
				PCM16:      pcm,
				SampleRate: rate,
			})
		},
		OnMCP: func(rpc wsclient.JSONRPCMessage) {
			t.emit(RealtimeEvent{Kind: EventMCP, MCPPayload: rpc})
		},
		OnError: func(msg string, fatal bool) {
			t.emit(RealtimeEvent{Kind: EventError, Text: msg, Fatal: fatal})
		},
	})
	return t, nil
}

func (t *CloudWSTransport) Mode() BackendMode { return ModeCloud }

func (t *CloudWSTransport) Events() <-chan RealtimeEvent { return t.events }

func (t *CloudWSTransport) Connect(_ context.Context, cfg ConnectConfig) error {
	t.mu.Lock()
	if cfg.UplinkFormat == "pcm" {
		t.uplinkFormat = "pcm"
	} else {
		t.uplinkFormat = "opus"
	}
	t.mu.Unlock()

	t.codec.ResetEncoder()
	t.codec.ResetDecoder()

	t.ws.Connect(wsclient.ConnectOptions{
		URL:          cfg.WSURL,
		DeviceID:     cfg.DeviceID,
		ClientID:     cfg.ClientID,
		AgentID:      cfg.AgentID,
		SessionID:    cfg.SessionID,
		Token:        cfg.Token,
		ListenMode:   cfg.ListenMode,
		UplinkFormat: t.uplinkFormat,
		Location:     cfg.Location,
		UserPersona:  cfg.UserPersona,
	})
	return nil
}

func (t *CloudWSTransport) Disconnect() error {
	t.ws.Disconnect(false)
	t.codec.ResetEncoder()
	t.codec.ResetDecoder()
	return nil
}

func (t *CloudWSTransport) ReconnectNow() error {
	t.ws.ReconnectNow()
	return nil
}

func (t *CloudWSTransport) SetListenMode(mode wsclient.ListenMode) {
	t.ws.SetListenMode(mode)
}

func (t *CloudWSTransport) SendListen(state string, mode wsclient.ListenMode, userPersona *string) error {
	if state == "start" {
		t.codec.ResetEncoder()
	}
	return t.ws.Send(wsclient.ClientListen{
		Type:        "listen",
		State:       state,
		Mode:        mode,
		UserPersona: userPersona,
	})
}

func (t *CloudWSTransport) SendText(turn TextTurn) error {
	return t.ws.SendExpiring(wsclient.ClientText{
		Type:         "text",
		Text:         turn.Text,
		Silent:       turn.Silent,
		SuppressTTS:  turn.SuppressTTS,
		AgentID:      turn.AgentID,
		UserPersona:  turn.UserPersona,
		DiaryContext: turn.DiaryContext,
	}, turn.QueueTTL)
}

func (t *CloudWSTransport) SendRegenerate(turn RegenerateTurn) error {
	return t.ws.SendExpiring(wsclient.ClientRegenerate{
		Type:        "regenerate",
		MessageID:   turn.MessageID,
		SuppressTTS: turn.SuppressTTS,
		UserPersona: turn.UserPersona,
	}, turn.QueueTTL)
}

func (t *CloudWSTransport) SendImage(turn ImageTurn) error {
	format := turn.Format
	if format == "" {
		format = "jpeg"
	}
	return t.ws.Send(wsclient.ClientImage{
		Type:        "image",
		ImageData:   base64.StdEncoding.EncodeToString(turn.JPEG),
		ImageFormat: format,
		Text:        turn.Text,
		SuppressTTS: turn.SuppressTTS,
	})
}

func (t *CloudWSTransport) SendAudioPCM16(samples []int16) error {
	if len(samples) == 0 {
		return nil
	}
	t.mu.Lock()
	fmtMode := t.uplinkFormat
	t.mu.Unlock()

	if fmtMode == "pcm" {
		return t.ws.SendAudio(opus.Int16ToPCM16LE(samples))
	}
	packets, err := t.codec.PushPCM16(samples)
	if err != nil {
		return err
	}
	for _, pkt := range packets {
		if err := t.ws.SendAudio(pkt); err != nil {
			return err
		}
	}
	return nil
}

func (t *CloudWSTransport) FlushAudioSilence() error {
	t.mu.Lock()
	fmtMode := t.uplinkFormat
	t.mu.Unlock()
	if fmtMode == "pcm" {
		return nil
	}
	pkts, err := t.codec.FlushSilence()
	if err != nil {
		return err
	}
	for _, pkt := range pkts {
		_ = t.ws.SendAudio(pkt)
	}
	return nil
}

func (t *CloudWSTransport) SendAbort(reason string) error {
	t.codec.ResetDecoder()
	return t.ws.Send(wsclient.ClientAbort{Type: "abort", Reason: reason})
}

func (t *CloudWSTransport) SendVideoControl(action string) error {
	return t.ws.SendImmediate(wsclient.ClientVideoControl{Type: "video_control", Action: action, State: action})
}

func (t *CloudWSTransport) SendVideoFrame(index int, tsMS int64, jpeg []byte) error {
	return t.ws.SendImmediate(wsclient.ClientVideoFrame{
		Type:       "video_frame",
		FrameIndex: index,
		Timestamp:  tsMS,
		Image:      base64.StdEncoding.EncodeToString(jpeg),
	})
}

func (t *CloudWSTransport) SendScreenState(state string, payload json.RawMessage) error {
	return t.ws.Send(wsclient.ClientScreenState{Type: "screen_state", State: state, Payload: payload})
}

func (t *CloudWSTransport) SendPresence(status string) error {
	return t.ws.Send(wsclient.ClientPresence{Type: "presence", Status: status})
}

func (t *CloudWSTransport) SendMCP(payload any) error {
	return t.ws.SendMCP(payload)
}

func (t *CloudWSTransport) UpdateToken(token string) {
	t.ws.UpdateToken(token)
}

func (t *CloudWSTransport) UpdateLocation(loc *wsclient.ClientLocation) {
	t.ws.UpdateLocation(loc)
}

func (t *CloudWSTransport) handleServerMessage(m wsclient.ServerMessage) {
	switch m.Type {
	case "stt":
		t.emit(RealtimeEvent{Kind: EventSTT, Text: m.Text, SessionID: m.SessionID})
	case "llm":
		t.emit(RealtimeEvent{Kind: EventLLM, Emotion: m.Emotion, Text: m.Text, SessionID: m.SessionID})
	case "tts":
		t.emit(RealtimeEvent{Kind: EventTTS, TTSState: m.State, Text: m.Text, Emotion: m.Emotion, SessionID: m.SessionID})
	case "server":
		if m.Status == "error" {
			t.emit(RealtimeEvent{Kind: EventServerError, Text: m.Message, SessionID: m.SessionID})
		}
	case "error":
		msg := m.Message
		if msg == "" {
			msg = m.Text
		}
		t.emit(RealtimeEvent{Kind: EventServerError, ErrorCode: m.Code, Text: msg, SessionID: m.SessionID})
	case "goodbye":
		msg := m.Message
		if msg == "" {
			msg = m.Reason
		}
		t.emit(RealtimeEvent{Kind: EventGoodbye, Text: msg, SessionID: m.SessionID})
	case "alarm":
		t.emit(RealtimeEvent{Kind: EventAlarm, Text: m.Action, RawAlarms: m.Alarms})
	}
}

func (t *CloudWSTransport) emit(ev RealtimeEvent) {
	select {
	case t.events <- ev:
	default:
		// Drop oldest non-audio event only under extreme backpressure; never deadlock WS reader.
		select {
		case <-t.events:
		default:
		}
		select {
		case t.events <- ev:
		default:
		}
	}
}
