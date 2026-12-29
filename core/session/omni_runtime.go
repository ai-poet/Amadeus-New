package session

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/providers/qwenmt"
	"github.com/ai-poet/amadeus-system-new/core/providers/tts/openaitts"
	"github.com/ai-poet/amadeus-system-new/core/providers/tts/qwenaudio"
	"github.com/ai-poet/amadeus-system-new/core/store"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

const omniLLMProvider = "omni"

func isOmniProvider(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), omniLLMProvider)
}

func omniConfigString(config map[string]interface{}, key, serverFallback string) string {
	if config != nil {
		if value, ok := config[key]; ok && value != nil {
			if text := strings.TrimSpace(fmt.Sprint(value)); text != "" {
				return text
			}
		}
	}
	return strings.TrimSpace(serverFallback)
}

// qwenTurnDetectionForConfig 构造千问 Realtime 会话的 turn_detection。
// 契约：自动拾音恒为 server_vad —— 断句/打断只由上游负责，本地 VAD 不参与。
// 三个可选调参从模型配置读取，缺省不写字段交上游默认：
//   - threshold：浮点 0–1（含端点，默认交上游 0.5）；
//   - prefix_padding_ms：整数 0–3000 ms（含端点，默认交上游 300）；
//   - silence_duration_ms：整数 200–6000 ms（含端点，默认交上游 800）。
//
// 非法值（非数字、NaN/Inf、越界）一律打印 Warn 日志并忽略，不 panic、不中断会话。
func qwenTurnDetectionForConfig(modelConfig map[string]interface{}) *omni.TurnDetection {
	const thresholdEps = 1e-9
	autoCreateResponse := false
	detection := &omni.TurnDetection{
		Type:           "server_vad",
		CreateResponse: &autoCreateResponse,
	}
	if rawThreshold := omniConfigString(modelConfig, "threshold", ""); rawThreshold != "" {
		if threshold, convErr := strconv.ParseFloat(strings.TrimSpace(rawThreshold), 64); convErr == nil &&
			!math.IsNaN(threshold) && !math.IsInf(threshold, 0) &&
			threshold >= -thresholdEps && threshold <= 1+thresholdEps {
			if threshold < 0 {
				threshold = 0
			} else if threshold > 1 {
				threshold = 1
			}
			detection.Threshold = &threshold
		} else {
			log.Warnf("忽略非法的 threshold=%q（需 0–1 的数值）", rawThreshold)
		}
	}
	if rawPrefix := omniConfigString(modelConfig, "prefix_padding_ms", ""); rawPrefix != "" {
		if prefixMS, convErr := strconv.Atoi(strings.TrimSpace(rawPrefix)); convErr == nil && prefixMS >= 0 && prefixMS <= 3000 {
			detection.PrefixPaddingMS = &prefixMS
		} else {
			log.Warnf("忽略非法的 prefix_padding_ms=%q（需 0–3000 的整数）", rawPrefix)
		}
	}
	if rawSilence := omniConfigString(modelConfig, "silence_duration_ms", ""); rawSilence != "" {
		if silenceMS, convErr := strconv.Atoi(strings.TrimSpace(rawSilence)); convErr == nil && silenceMS >= 200 && silenceMS <= 6000 {
			detection.SilenceDurationMS = &silenceMS
		} else {
			log.Warnf("忽略非法的 silence_duration_ms=%q（需 200–6000 的整数）", rawSilence)
		}
	}
	return detection
}

// qwenSessionConfig builds the Qwen-Omni-Realtime session.update payload.
// The session voice comes only from the explicit "voice" entry (a session
// voice, see config.ProviderProfile.SessionVoice). The external TTS voice
// (CosyVoice "longanyang" etc.) lives in cfg.Tts.Config and is never copied
// here: the realtime endpoint rejects those names with
// "Voice 'longanyang' is not supported" and the turn ends with no reply.
// With no session voice, native audio falls back to the dialect default
// (Tina) and text-only turns omit the voice.
func qwenSessionConfig(modelCfg map[string]interface{}, textOnly bool) omni.SessionConfig {
	return omni.DefaultQwenSessionConfig(textOnly,
		omniConfigString(modelCfg, "voice", ""),
		omniConfigString(modelCfg, "transcription_model", ""))
}

func (s *ChatSession) effectiveInstructions() string {
	cfg := s.clientState.DeviceConfig
	prompt := EffectiveSystemPrompt(cfg.SystemPrompt, cfg.UserPersona, cfg.UserProfile, cfg.MemoryContext)
	prompt = joinInstructions(prompt, voiceStyleSystemPrompt(true))
	prompt = joinInstructions(prompt, ScreenUntrustedDataPrompt)
	return joinInstructions(prompt, CurrentContextPrompt(contextNowFunc(), ""))
}

func (s *ChatSession) startOmniSession(o Options) error {
	state := s.clientState
	cfg := state.DeviceConfig
	modelCfg := cfg.Llm.Config
	upstreamURL := omniConfigString(modelCfg, "url", "")
	model := omniConfigString(modelCfg, "model", cfg.Llm.Model)
	dialect := omni.DetectDialect(upstreamURL, model, omniConfigString(modelCfg, "dialect", ""))
	apiKey := omniConfigString(modelCfg, "api_key", "")
	if !isOmniProvider(cfg.Llm.Provider) || upstreamURL == "" || model == "" || apiKey == "" {
		return fmt.Errorf("omni needs a provider, URL, model and API key")
	}
	// The whole MCP tool state flow — subscribe, first list, handshake
	// publish and the final authoritative re-list — is serialised by refreshMu
	// so a subscription-triggered refresh cannot interleave with the handshake
	// snapshot.
	//
	// The subscription is registered before the first ListTools. A change that
	// lands between ListTools and the subscription (its notification would be
	// dropped while nobody is subscribed) is still compensated: after Start the
	// final alignment re-lists the visible tools unconditionally and pushes
	// whatever differs from the handshake snapshot.
	refreshLocked := false
	unlockRefresh := func() {
		if refreshLocked {
			refreshLocked = false
			s.refreshMu.Unlock()
		}
	}
	if s.mcpClient != nil {
		s.refreshMu.Lock()
		refreshLocked = true
		unsub := s.mcpClient.OnToolsChanged(func() {
			go s.refreshOmniTools(s.ctx)
		})
		s.mcpUnsub = unsub
	}
	tools, definitions, err := s.loadOmniTools(s.ctx)
	if err != nil {
		unlockRefresh()
		return err
	}
	s.setOmniTools(tools, definitions)
	mode := OmniTTSModeExternalTTS
	if o.NativeAudio {
		mode = OmniTTSModeAudio
	}
	var sc omni.SessionConfig
	if dialect == omni.DialectQwen {
		sc = qwenSessionConfig(modelCfg, !o.NativeAudio)
		sc.TurnDetection = qwenTurnDetectionForConfig(modelCfg)
	} else {
		sc = omni.DefaultSessionConfig()
		create := false
		sc.TurnDetection.CreateResponse = &create
		sc.Audio.Input.TurnDetection = sc.TurnDetection
		sc.Audio.Input.Transcription = &omni.InputTranscription{Model: omniConfigString(modelCfg, "transcription_model", "whisper-1")}
		if !o.NativeAudio {
			sc.Modalities = []string{"text"}
		}
	}
	sc.Instructions, sc.Tools = s.effectiveInstructions(), definitions

	var externalTTS OmniExternalTTS
	if !o.NativeAudio {
		if strings.EqualFold(strings.TrimSpace(cfg.Tts.Provider), "off") && o.Synthesizer == nil {
			externalTTS = &textOnlyExternalTTS{transport: s.transport}
		} else {
			if o.Synthesizer == nil {
				switch strings.ToLower(strings.TrimSpace(cfg.Tts.Provider)) {
				case "qwen_audio_tts":
					o.Synthesizer = qwenaudio.NewQwenAudioTTSProvider(cfg.Tts.Config)
				case "openai_tts":
					o.Synthesizer = openaitts.NewOpenAITTSProvider(cfg.Tts.Config)
				default:
					unlockRefresh()
					return ErrNoExternalTTS
				}
			}
			if o.Translator == nil && cfg.TranslateLLM.Provider != "" && cfg.TTSLanguage != "" {
				translate := cfg.TranslateLLM
				o.Translator = qwenmt.Client{
					URL:    omniConfigString(translate.Config, "base_url", ""),
					APIKey: omniConfigString(translate.Config, "api_key", ""),
					Model:  omniConfigString(translate.Config, "model", translate.Model),
				}
			}
			s.ttsManager = &TTSManager{
				transport:      s.transport,
				synthesizer:    o.Synthesizer,
				translator:     o.Translator,
				targetLanguage: cfg.TTSLanguage,
			}
			externalTTS = &omniManagerExternalTTS{manager: s.ttsManager}
		}
	}

	native := &omniTransportOutput{transport: s.transport}
	callbacks := OmniCallbacks{
		InputTranscript: func(text string) {
			s.saveOmniMessage("user", text)
			s.checkTransport(s.transport.SendAsrResult(text))
		},
		AssistantTranscript: func(text string) {
			s.emit(transport.Event{Kind: transport.AssistantTranscript, Text: text})
			s.checkTransport(s.transport.SendLLMEmotionOnly(detectTurnEmotion(text)))
		},
		PersistAssistantTranscript: func(text string) { s.saveOmniMessage("assistant", text) },
		SpeechStarted:              func() { s.emit(transport.Event{Kind: transport.SpeechStarted}) },
		SpeechStopped:              func() { s.emit(transport.Event{Kind: transport.SpeechStopped}) },
		ResponseDone: func(id string) {
			s.checkTransport(native.finish())
			s.emit(transport.Event{Kind: transport.ResponseDone, ResponseID: id})
		},
		Interrupted: func() {
			s.checkTransport(native.finish())
			s.emit(transport.Event{Kind: transport.Interrupted})
		},
		RequestError: func(code string) {
			s.emit(transport.Event{Kind: transport.ServerError, Text: personaErrorText(&state, ""), Err: fmt.Errorf("omni request error: %s", code)})
		},
		UpstreamError: func(summary string) {
			s.emit(transport.Event{Kind: transport.ServerError, Text: personaErrorText(&state, ""), Err: errors.New(summary)})
		},
		TurnEnded: func(ended TurnEnded) {
			err := ended.Err
			if err == nil {
				err = fmt.Errorf("omni session ended: %s", ended.Reason)
			}
			s.fail(err)
		},
		TextOnly: func(text string, done bool) error {
			if text != "" {
				return s.transport.SendSentenceStart(text)
			}
			return nil
		},
	}
	if o.NativeAudio {
		callbacks.Audio = func(pcm []byte) { s.checkTransport(native.Audio(pcm)) }
		callbacks.Text = func(text string) { s.checkTransport(s.transport.SendSentenceStart(text)) }
		callbacks.PlaybackPending = native.pending
	} else if s.ttsManager != nil {
		callbacks.PlaybackPending = s.ttsManager.pending
	}

	idle := o.IdleClose
	if idle == 0 {
		idle = 240 * time.Second
	}
	// initialHash is the hash of the definitions actually sent in the
	// handshake session.update below: only that snapshot is marked applied once
	// Start succeeds, never whatever the desired snapshot is at that moment.
	initialHash := hashOmniTools(definitions)
	omniSession, err := NewOmniSession(OmniSessionConfig{
		BaseContext:           s.ctx,
		HandshakeTimeout:      o.HandshakeTimeout,
		TurnTimeout:           o.TurnTimeout,
		IdleClose:             idle,
		UserPersona:           func() string { return cfg.UserPersona },
		EffectiveInstructions: s.effectiveInstructions,
		TakeVideoFrames:       s.takeCachedVideoFrames,
		Upstream: omni.ClientConfig{
			URL:              upstreamURL,
			Model:            model,
			Dialect:          dialect,
			APIKey:           apiKey,
			Dialer:           o.Dialer,
			HandshakeTimeout: o.HandshakeTimeout,
		},
		InputFormat: state.InputAudioFormat,
		Session:     sc,
		TTSMode:     mode,
		ExternalTTS: externalTTS,
		ToolExecutor: func(ctx context.Context, name, arguments string) (string, error) {
			return executeOmniTool(ctx, s.currentOmniTools(), name, arguments)
		},
		Callbacks: callbacks,
	})
	if err != nil {
		unlockRefresh()
		return err
	}
	if err := omniSession.Start(s.ctx); err != nil {
		unlockRefresh()
		return err
	}
	s.mu.Lock()
	s.omniSession = omniSession
	s.mu.Unlock()
	// The handshake session.update carried exactly these definitions.
	s.markToolsApplied(initialHash)
	if s.mcpClient != nil {
		// Final authoritative alignment (still under refreshMu): always re-list
		// the visible tools and push whatever differs from the handshake
		// snapshot. This covers a change that landed between the first list
		// and the subscription, a toggle landing while Start was dialling or
		// handshaking (no OmniSession existed to push it), and a list that ran
		// before the session was published.
		s.relistOmniToolsLocked(s.ctx)
		if err := s.pushOmniToolsLocked(); err != nil {
			log.Warnf("omni: final tool alignment failed: %v", err)
		}
	}
	unlockRefresh()
	return s.replayOmniHistory(omniSession.client)
}

func initHistoryMessages(cfg config.UConfig) (store.History, error) {
	if cfg.ChatHistoryConf != 0 && cfg.HistoryPath != "" {
		return store.OpenJSON(cfg.HistoryPath)
	}
	return &store.Memory{}, nil
}
