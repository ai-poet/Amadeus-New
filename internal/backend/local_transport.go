package backend

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/opus"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/core/transport"
	amstage "github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

// LocalDirectTransport connects in-process directly to core/session using raw
// PCM16 without any loopback HTTP/WS hop or Opus transcoding (100% pure Go, zero cgo).
type LocalDirectTransport struct {
	mu          sync.Mutex
	mcpClient   *mcp.Client
	sess        *session.ChatSession
	cfg         ConnectConfig
	listenMode  wsclient.ListenMode
	events      chan RealtimeEvent
	connected   bool
}

func NewLocalDirectTransport(mcpClient *mcp.Client) *LocalDirectTransport {
	return &LocalDirectTransport{
		mcpClient:  mcpClient,
		listenMode: wsclient.ListenManual,
		events:     make(chan RealtimeEvent, 256),
	}
}

func (t *LocalDirectTransport) Mode() BackendMode { return ModeLocal }

func (t *LocalDirectTransport) Events() <-chan RealtimeEvent { return t.events }

func (t *LocalDirectTransport) Connect(ctx context.Context, cfg ConnectConfig) error {
	_ = t.Disconnect()

	t.mu.Lock()
	t.cfg = cfg
	if cfg.ListenMode != "" {
		t.listenMode = cfg.ListenMode
	}
	t.mu.Unlock()

	t.emit(RealtimeEvent{Kind: EventState, State: wsclient.StateConnecting})

	provider := config.LocalConfigProvider{Path: cfg.ConfigPath}
	localOut := transport.LocalTransport{
		SampleRate: 24000,
		OnEvent: func(e transport.Event) error {
			t.handleLocalEvent(e)
			return nil
		},
	}

	sess, err := session.Start(ctx, provider, localOut, session.Options{
		MCP: t.mcpClient,
	})
	if err != nil {
		t.emit(RealtimeEvent{Kind: EventError, Text: err.Error(), Fatal: true})
		t.emit(RealtimeEvent{Kind: EventState, State: wsclient.StateFailed})
		return err
	}

	t.mu.Lock()
	t.sess = sess
	t.connected = true
	t.mu.Unlock()

	t.emit(RealtimeEvent{Kind: EventState, State: wsclient.StateConnected})
	t.emit(RealtimeEvent{
		Kind:      EventReady,
		SessionID: "local",
		AgentID:   "local",
		AudioParams: wsclient.AudioParams{
			Format:        "pcm",
			SampleRate:    24000,
			Channels:      1,
			FrameDuration: 20,
		},
	})
	return nil
}

func (t *LocalDirectTransport) Disconnect() error {
	t.mu.Lock()
	sess := t.sess
	t.sess = nil
	t.connected = false
	t.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	t.emit(RealtimeEvent{Kind: EventState, State: wsclient.StateClosed})
	return nil
}

func (t *LocalDirectTransport) ReconnectNow() error {
	t.mu.Lock()
	cfg := t.cfg
	t.mu.Unlock()
	return t.Connect(context.Background(), cfg)
}

func (t *LocalDirectTransport) SetListenMode(mode wsclient.ListenMode) {
	t.mu.Lock()
	t.listenMode = mode
	t.mu.Unlock()
}

func (t *LocalDirectTransport) SendListen(_ string, mode wsclient.ListenMode, _ *string) error {
	if mode != "" {
		t.SetListenMode(mode)
	}
	return nil
}

func (t *LocalDirectTransport) SendText(turn TextTurn) error {
	t.mu.Lock()
	sess := t.sess
	t.mu.Unlock()
	if sess == nil {
		return errors.New("local session not connected")
	}
	return sess.SendText(context.Background(), turn.Text, turn.SuppressTTS)
}

func (t *LocalDirectTransport) SendRegenerate(_ RegenerateTurn) error {
	return errors.New("本地直连模式暂不支持服务端重新生成")
}

func (t *LocalDirectTransport) SendImage(turn ImageTurn) error {
	t.mu.Lock()
	sess := t.sess
	t.mu.Unlock()
	if sess == nil {
		return errors.New("local session not connected")
	}
	prompt := turn.Text
	if prompt == "" {
		prompt = "请描述这张图片"
	}
	return sess.SendText(context.Background(), prompt, turn.SuppressTTS)
}

func (t *LocalDirectTransport) SendAudioPCM16(samples []int16) error {
	t.mu.Lock()
	sess := t.sess
	t.mu.Unlock()
	if sess == nil || len(samples) == 0 {
		return nil
	}
	return sess.AppendAudio(opus.Int16ToPCM16LE(samples))
}

func (t *LocalDirectTransport) FlushAudioSilence() error { return nil }

func (t *LocalDirectTransport) SendAbort(_ string) error {
	t.mu.Lock()
	sess := t.sess
	t.mu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.Interrupt()
}

func (t *LocalDirectTransport) SendVideoControl(_ string) error                  { return nil }
func (t *LocalDirectTransport) SendVideoFrame(_ int, _ int64, _ []byte) error    { return nil }
func (t *LocalDirectTransport) SendScreenState(_ string, _ json.RawMessage) error { return nil }
func (t *LocalDirectTransport) SendPresence(_ string) error                      { return nil }
func (t *LocalDirectTransport) SendMCP(_ any) error                              { return nil }

func (t *LocalDirectTransport) handleLocalEvent(e transport.Event) {
	switch e.Kind {
	case transport.UserTranscript:
		t.emit(RealtimeEvent{Kind: EventSTT, Text: e.Text, SessionID: "local"})
	case transport.Emotion:
		t.emit(RealtimeEvent{Kind: EventLLM, Emotion: amstage.Emotion(e.Text), SessionID: "local"})
	case transport.TTSStart:
		t.emit(RealtimeEvent{Kind: EventTTS, TTSState: "start", SessionID: "local"})
	case transport.SentenceStart:
		t.emit(RealtimeEvent{Kind: EventTTS, TTSState: "sentence_start", Text: e.Text, SessionID: "local"})
	case transport.SentenceEnd:
		t.emit(RealtimeEvent{Kind: EventTTS, TTSState: "sentence_end", Text: e.Text, SessionID: "local"})
	case transport.TTSStop:
		t.emit(RealtimeEvent{Kind: EventTTS, TTSState: "stop", SessionID: "local"})
	case transport.Audio:
		if len(e.PCM) > 0 {
			rate := e.SampleRate
			if rate <= 0 {
				rate = 24000
			}
			t.emit(RealtimeEvent{
				Kind:       EventAudioPCM,
				PCM16:      opus.PCM16LEToInt16(e.PCM),
				SampleRate: rate,
			})
		}
	case transport.ServerError:
		msg := e.Text
		if msg == "" && e.Err != nil {
			msg = e.Err.Error()
		}
		t.emit(RealtimeEvent{Kind: EventServerError, Text: msg, SessionID: "local"})
	}
}

func (t *LocalDirectTransport) emit(ev RealtimeEvent) {
	select {
	case t.events <- ev:
	default:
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
