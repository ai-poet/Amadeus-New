// Package session hosts a realtime conversation in the caller's process.
package session

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/session/intent"
	"github.com/ai-poet/amadeus-system-new/core/store"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

var ErrNoExternalTTS = errors.New("external TTS provider is not configured")

type Options struct {
	// Nil dependencies use the Qwen providers from the user's config.
	Dialer           *websocket.Dialer
	Synthesizer      Synthesizer
	Translator       Translator
	HandshakeTimeout time.Duration
	TurnTimeout      time.Duration
	// IdleClose defaults to 4 minutes; use a negative duration to disable it.
	IdleClose time.Duration
	// NativeAudio requests PCM from realtime instead of translating and synthesizing its text.
	NativeAudio bool
	// MCP connects the session to the built-in client MCP server in-process.
	MCP *mcp.Client
	// DisableHistory keeps the session strictly ephemeral in RAM without loading
	// or writing cfg.HistoryPath on disk (used by one-shot screen commentary so
	// internal anti-injection prompts never pollute or race with main chat history).
	DisableHistory bool
}

type ChatSession struct {
	ctx              context.Context
	cancel           context.CancelFunc
	clientState      ClientState
	transport        transport.ServerTransport
	history          store.History
	omniSession      *OmniSession
	chatSession      *chatCompletionsSession
	ttsManager       *TTSManager
	mcpClient        *mcp.Client
	mcpUnsub         func()
	toolsMu          sync.RWMutex
	toolsMap         map[string]intent.InvokableTool
	toolsHash        string
	toolsAppliedHash string
	// refreshMu serialises all MCP tool list+push work: the handshake's
	// subscribe/load/publish/final alignment and every subscription-triggered
	// refresh (the *_Locked helpers expect it held).
	refreshMu        sync.Mutex
	videoFrameMu     sync.RWMutex
	videoFrameBuffer []VideoFrame
	closeOnce        sync.Once
	mu               sync.Mutex
	err              error
}

// Start loads the local profile, prepares history, and connects to realtime.
// Cancel the parent context or call Close to release the session resources.
func Start(ctx context.Context, configProvider config.UserConfigProvider, output transport.ServerTransport, options Options) (*ChatSession, error) {
	if configProvider == nil {
		return nil, errors.New("session requires a local config provider")
	}
	if output == nil {
		output = transport.LocalTransport{}
	}
	request := config.UserConfigRequest{DeviceID: "cli", AgentID: "local"}
	cfg, err := configProvider.GetUserConfigWithContext(ctx, request)
	if err != nil {
		return nil, err
	}
	var history store.History
	if options.DisableHistory {
		history = &store.Memory{}
	} else {
		history, err = initHistoryMessages(cfg)
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &ChatSession{
		ctx: ctx, cancel: cancel, transport: output, history: history,
		mcpClient: options.MCP,
		clientState: ClientState{
			DeviceID: request.DeviceID, AgentID: request.AgentID, SessionID: "local",
			InputAudioFormat: omniNativeFormat(),
			DeviceConfig:     cfg,
		},
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Llm.Provider), "openai_chat") {
		if err := s.startChatCompletionsSession(options); err != nil {
			_ = s.Close()
			return nil, err
		}
		return s, nil
	}
	if cfg.NativeAudio {
		options.NativeAudio = true
	}
	if err := s.startOmniSession(options); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// AppendAudio sends little-endian PCM16, 16 kHz mono. At microphone speed,
// pass one InputFrameBytes chunk every InputFrameMS milliseconds.
func (s *ChatSession) AppendAudio(pcm []byte) error {
	if s.chatSession != nil {
		return s.chatSession.AppendAudio(pcm)
	}
	return s.omniSession.AppendAudio(pcm)
}

// CommitAudio flushes buffered audio for non-realtime providers with STT configured.
func (s *ChatSession) CommitAudio(ctx context.Context) error {
	if s.chatSession != nil {
		return s.chatSession.CommitAudio(ctx)
	}
	return nil
}

func (s *ChatSession) Interrupt() error {
	if s.chatSession != nil {
		return s.chatSession.Interrupt()
	}
	return s.omniSession.Interrupt()
}

func (s *ChatSession) State() OmniState {
	if s.chatSession != nil {
		return s.chatSession.State()
	}
	return s.omniSession.State()
}

func (s *ChatSession) History() []store.Message { return s.history.Messages() }
func (s *ChatSession) HistoryPath() string      { return s.clientState.DeviceConfig.HistoryPath }
func (s *ChatSession) Done() <-chan struct{}    { return s.ctx.Done() }

func (s *ChatSession) SendText(ctx context.Context, text string, textOnly bool) error {
	if s.chatSession != nil {
		return s.chatSession.SendText(ctx, text, textOnly)
	}
	return s.omniSession.createUserMessage(withSuppressTTS(ctx, textOnly), []omni.ConversationContent{
		{Type: "input_text", Text: text},
	})
}

func (s *ChatSession) SendImage(ctx context.Context, dataURL, prompt string, textOnly bool) error {
	if s.chatSession != nil {
		return s.chatSession.SendImage(ctx, dataURL, prompt, textOnly)
	}
	content := []omni.ConversationContent{
		{Type: "input_image", ImageURL: dataURL},
	}
	if p := strings.TrimSpace(prompt); p != "" {
		content = append(content, omni.ConversationContent{Type: "input_text", Text: p})
	}
	return s.omniSession.createUserMessage(withSuppressTTS(ctx, textOnly), content)
}

func (s *ChatSession) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	return s.ctx.Err()
}

func (s *ChatSession) Close() error {
	s.closeOnce.Do(func() {
		// Remove only this session's subscription: other sessions share the
		// same MCP client and must keep receiving tool-change notifications.
		if s.mcpUnsub != nil {
			s.mcpUnsub()
			s.mcpUnsub = nil
		}
		s.cancel()
		s.mu.Lock()
		omni := s.omniSession
		chat := s.chatSession
		s.mu.Unlock()
		if chat != nil {
			_ = chat.Close()
		}
		if omni != nil {
			_ = omni.Close()
			omni.wg.Wait()
			if tts := omni.externalTTS; tts != nil {
				tts.Interrupt()
			}
		}
	})
	return nil
}

func (s *ChatSession) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
	s.cancel()
}

func (s *ChatSession) checkTransport(err error) {
	if err != nil {
		s.fail(err)
	}
}

func (s *ChatSession) emit(event transport.Event) {
	s.checkTransport(s.transport.Emit(event))
}
