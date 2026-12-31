package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// ProviderKind identifies the wire protocol of a configured provider profile.
type ProviderKind string

const (
	ProviderCloudOfficial  ProviderKind = "cloud_official"  // 赛灵默认云端（内置）
	ProviderRealtimeQwen   ProviderKind = "realtime_qwen"   // 本地服务：通义千问 Qwen-Omni-Realtime
	ProviderRealtimeOpenAI ProviderKind = "realtime_openai" // 本地服务：OpenAI Realtime 或兼容中转
	ProviderChatOpenAI     ProviderKind = "chat_openai"     // 本地服务：OpenAI Chat Completions (DeepSeek/Claude/Ollama...)
)

// TTSMode selects how assistant speech is synthesized for local provider profiles.
type TTSMode string

const (
	TTSModeNative TTSMode = "native"     // Realtime 原生语音（omni_audio）
	TTSModeQwen   TTSMode = "qwen_tts"   // Qwen CosyVoice 外置 TTS
	TTSModeOpenAI TTSMode = "openai_tts" // OpenAI 兼容 /v1/audio/speech
	TTSModeOff    TTSMode = "off"        // 纯文字回复，不合成语音
)

const (
	BuiltinCloudOfficialID = "cloud-official"
	LegacyLocalProfileID   = "legacy-local"

	OpenAIRealtimeURL      = "wss://api.openai.com/v1/realtime"
	OpenAIRealtimeMod      = "gpt-realtime"
	OpenAIChatBaseURL      = "https://api.openai.com/v1"
	OpenAITTSModel         = "gpt-4o-mini-tts"
	OpenAITTSVoice         = "alloy"
	QwenDefaultProfileName = "千问（Qwen）"
	ProvidersVersion       = 2

	// QwenAudioCloneTTSModel is the DashScope TTS model that serves cloned
	// Qwen-Audio voices. A profile that switches to a cloned voice is moved to
	// this model (and TTSModeQwen) automatically.
	QwenAudioCloneTTSModel = "qwen-audio-3.1-tts-plus"
	// QwenAudioCloneRegionDefault is the DashScope region used to create and
	// delete clone voices when a profile carries no voiceCloneRegion.
	QwenAudioCloneRegionDefault = "beijing"
)

// ErrPlaceholderAPIKey is returned when a profile carries an obvious example
// key (e.g. sk-ws-INVALID-TEST-KEY) instead of a real credential.
var ErrPlaceholderAPIKey = errors.New(PlaceholderAPIKeyMessage)

// ProviderProfile defines a saved backend configuration.
type ProviderProfile struct {
	ID   string       `json:"id"`
	Name string       `json:"name"`
	Kind ProviderKind `json:"kind"`

	// Cloud endpoints (cloud_official)
	ManagerURL string `json:"managerURL,omitempty"`
	WSURL      string `json:"wsURL,omitempty"`

	// Model endpoints (realtime_* / chat_openai)
	EndpointURL string `json:"endpointURL,omitempty"`
	Model       string `json:"model,omitempty"`
	Dialect     string `json:"dialect,omitempty"`   // "", "qwen", "openai"
	SecretRef   string `json:"secretRef,omitempty"` // Key ID in SecretStore
	APIKey      string `json:"apiKey,omitempty"`    // In-memory or legacy config.json only; stripped before saving providers.json

	// Optional speech synthesis and transcription
	TTSMode        TTSMode  `json:"ttsMode,omitempty"`
	TTSEndpointURL string   `json:"ttsEndpointURL,omitempty"`
	TTSModel       string   `json:"ttsModel,omitempty"`
	TTSVoice       string   `json:"ttsVoice,omitempty"`
	TTSSecretRef   string   `json:"ttsSecretRef,omitempty"`
	TTSAPIKey      string   `json:"ttsApiKey,omitempty"` // In-memory only; stripped before saving
	STTModel       string   `json:"sttModel,omitempty"`
	STTEndpointURL string   `json:"sttEndpointURL,omitempty"`
	STTSecretRef   string   `json:"sttSecretRef,omitempty"`
	STTAPIKey      string   `json:"sttApiKey,omitempty"` // In-memory only; stripped before saving
	TranslateTo    string   `json:"translateTo,omitempty"`
	LanguageHints  []string `json:"languageHints,omitempty"`

	// SessionVoice is the voice of the realtime session itself (sent as the
	// session.update "voice"). It is separate from TTSVoice on purpose:
	// TTSVoice names an external TTS voice (e.g. CosyVoice "longanyang"),
	// which the qwen realtime endpoint rejects with "Voice ... is not
	// supported". Blank means "let the dialect default decide" (Tina for
	// qwen native audio; "alloy" for openai realtime).
	SessionVoice string `json:"sessionVoice,omitempty"`

	// VoiceClone describes the user's own cloned TTS voice for this profile
	// (DashScope Qwen-Audio voice enrollment, created with this profile's own
	// API key). It is stored only in the per-user ~/.amadeus/providers.json and
	// never shared. Voices are account-bound: a clone made with key A cannot
	// be used with key B.
	VoiceClone *VoiceCloneInfo `json:"voiceClone,omitempty"`
	// VoiceCloneRegion is the DashScope region (beijing|singapore) used for
	// the voice-enrollment (customization) endpoint; empty means beijing.
	// LegacyRegion reads the "region" key older builds may have stored.
	VoiceCloneRegion string `json:"voiceCloneRegion,omitempty"`
	LegacyRegion     string `json:"region,omitempty"`

	// Optional persona override (falls back to DefaultRole when blank)
	Role         Role              `json:"role,omitempty"`
	ExtraHeaders map[string]string `json:"extraHeaders,omitempty"`

	Builtin  bool `json:"builtin,omitempty"`
	ReadOnly bool `json:"readOnly,omitempty"`
}

// VoiceCloneInfo remembers a cloned TTS voice created for a profile, plus the
// provider's previous TTS voice so the user can switch back. The API key
// fingerprint (never the key itself) marks which account owns the voice.
type VoiceCloneInfo struct {
	VoiceID        string `json:"voiceId"`
	Name           string `json:"name"`
	TargetModel    string `json:"targetModel,omitempty"`
	Region         string `json:"region,omitempty"`
	KeyFingerprint string `json:"keyFingerprint,omitempty"`
	CreatedAt      string `json:"createdAt,omitempty"`
	// PreviousVoice/PreviousModel/PreviousTTSMode are the profile's TTS
	// settings right before the first clone was applied, restored by
	// 「换回默认音色」 (ClearVoiceClone).
	PreviousVoice   string  `json:"previousVoice,omitempty"`
	PreviousModel   string  `json:"previousModel,omitempty"`
	PreviousTTSMode TTSMode `json:"previousTtsMode,omitempty"`
}

// ProviderProfileView is the sanitized representation returned to the frontend.
// It never contains plaintext API keys.
type ProviderProfileView struct {
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	Kind            ProviderKind `json:"kind"`
	ManagerURL      string       `json:"managerURL,omitempty"`
	WSURL           string       `json:"wsURL,omitempty"`
	EndpointURL     string       `json:"endpointURL,omitempty"`
	Model           string       `json:"model,omitempty"`
	Dialect         string       `json:"dialect,omitempty"`
	HasAPIKey       bool         `json:"hasApiKey"`
	APIKeyMasked    string       `json:"apiKeyMasked,omitempty"`
	TTSMode         TTSMode      `json:"ttsMode,omitempty"`
	TTSEndpointURL  string       `json:"ttsEndpointURL,omitempty"`
	TTSModel        string       `json:"ttsModel,omitempty"`
	TTSVoice        string       `json:"ttsVoice,omitempty"`
	HasTTSAPIKey    bool         `json:"hasTtsApiKey"`
	TTSAPIKeyMasked string       `json:"ttsApiKeyMasked,omitempty"`
	STTModel        string       `json:"sttModel,omitempty"`
	STTEndpointURL  string       `json:"sttEndpointURL,omitempty"`
	HasSTTAPIKey    bool         `json:"hasSttApiKey"`
	// SessionVoice mirrors ProviderProfile.SessionVoice so clients can tell
	// the realtime session voice apart from TTSVoice (R-01).
	SessionVoice          string            `json:"sessionVoice,omitempty"`
	VoiceClone            *VoiceCloneInfo   `json:"voiceClone,omitempty"`
	VoiceCloneRegion      string            `json:"voiceCloneRegion,omitempty"`
	VoiceCloneKeyMismatch bool              `json:"voiceCloneKeyMismatch,omitempty"`
	TTSEffectiveModel     string            `json:"ttsEffectiveModel,omitempty"`
	TranslateTo           string            `json:"translateTo,omitempty"`
	LanguageHints         []string          `json:"languageHints,omitempty"`
	Role                  Role              `json:"role,omitempty"`
	ExtraHeaders          map[string]string `json:"extraHeaders,omitempty"`
	Builtin               bool              `json:"builtin,omitempty"`
	ReadOnly              bool              `json:"readOnly,omitempty"`
	IsCloud               bool              `json:"isCloud"`
	SupportsVoiceInput    bool              `json:"supportsVoiceInput"`
	SupportsTTS           bool              `json:"supportsTts"`
}

// ProviderPreset describes a quick-start template shown in the UI.
type ProviderPreset struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Description    string       `json:"description"`
	Kind           ProviderKind `json:"kind"`
	ManagerURL     string       `json:"managerURL,omitempty"`
	WSURL          string       `json:"wsURL,omitempty"`
	EndpointURL    string       `json:"endpointURL,omitempty"`
	Model          string       `json:"model,omitempty"`
	Dialect        string       `json:"dialect,omitempty"`
	TTSMode        TTSMode      `json:"ttsMode,omitempty"`
	TTSEndpointURL string       `json:"ttsEndpointURL,omitempty"`
	TTSModel       string       `json:"ttsModel,omitempty"`
	TTSVoice       string       `json:"ttsVoice,omitempty"`
	NeedsAPIKey    bool         `json:"needsApiKey"`
}

// ProfilesFile is persisted to providers.json (without plaintext keys).
type ProfilesFile struct {
	Version  int               `json:"version"`
	ActiveID string            `json:"activeId"`
	Profiles []ProviderProfile `json:"profiles"`
}

// ApplyProviderDefaults populates blank protocol-specific fields with sensible
// defaults without ever overwriting non-empty values provided by the user.
// For realtime_qwen, supplying only Kind and APIKey yields a complete, valid
// profile (name, Realtime WebSocket URL, model, dialect, and CosyVoice TTS).
func ApplyProviderDefaults(p ProviderProfile) ProviderProfile {
	p.Kind = ProviderKind(strings.ToLower(strings.TrimSpace(string(p.Kind))))
	switch p.Kind {
	case ProviderRealtimeQwen:
		if strings.TrimSpace(p.Name) == "" {
			p.Name = QwenDefaultProfileName
		}
		if strings.TrimSpace(p.EndpointURL) == "" {
			p.EndpointURL = RealtimeURL
		}
		if strings.TrimSpace(p.Model) == "" {
			p.Model = RealtimeModel
		}
		if strings.TrimSpace(p.Dialect) == "" {
			p.Dialect = "qwen"
		}
		if strings.TrimSpace(string(p.TTSMode)) == "" {
			p.TTSMode = TTSModeQwen
		}
		if p.EffectiveTTSMode() == TTSModeQwen && isCloneTTSVoice(p.TTSVoice) {
			// A cloned Qwen-Audio voice belongs to the clone-target model (the
			// voice id is prefixed qwen-audio-...): a blank model or a CosyVoice
			// model would be rejected by DashScope, so move it to the clone model.
			if tm := strings.TrimSpace(p.TTSModel); tm == "" || strings.HasPrefix(strings.ToLower(tm), "cosyvoice-") {
				p.TTSModel = QwenAudioCloneTTSModel
			}
		}
		if p.EffectiveTTSMode() == TTSModeQwen {
			// The form's placeholder is cosyvoice-v3-flash, but an untouched
			// placeholder or a legacy prefill may still carry
			// cosyvoice-v3.5-flash. That model only synthesizes cloned or
			// designed voices and rejects the public TTSVoice with
			// "Invalid voice, SetVoice failed", so a qwen profile that uses
			// the public system voice must fall back to TTSModel.
			ttsModel := strings.TrimSpace(p.TTSModel)
			if ttsModel == "" || (strings.EqualFold(ttsModel, legacyCloneOnlyTTSModel) && isPublicQwenSystemVoice(p.TTSVoice)) {
				p.TTSModel = TTSModel
			}
			if strings.TrimSpace(p.TTSVoice) == "" {
				p.TTSVoice = TTSVoice
			}
			if strings.TrimSpace(p.TTSEndpointURL) == "" {
				p.TTSEndpointURL = TTSInferenceURL
			}
		}
	case ProviderRealtimeOpenAI:
		if strings.TrimSpace(p.Name) == "" {
			p.Name = "OpenAI 实时语音"
		}
		if strings.TrimSpace(p.EndpointURL) == "" {
			p.EndpointURL = OpenAIRealtimeURL
		}
		if strings.TrimSpace(p.Model) == "" {
			p.Model = OpenAIRealtimeMod
		}
		if strings.TrimSpace(p.Dialect) == "" {
			p.Dialect = "openai"
		}
		if strings.TrimSpace(string(p.TTSMode)) == "" {
			p.TTSMode = TTSModeNative
		}
		if p.EffectiveTTSMode() == TTSModeQwen && isCloneTTSVoice(p.TTSVoice) {
			if tm := strings.TrimSpace(p.TTSModel); tm == "" || strings.HasPrefix(strings.ToLower(tm), "cosyvoice-") {
				p.TTSModel = QwenAudioCloneTTSModel
			}
		}
	case ProviderChatOpenAI:
		if strings.TrimSpace(p.Name) == "" {
			p.Name = "通用文本模型"
		}
		if strings.TrimSpace(string(p.TTSMode)) == "" {
			p.TTSMode = TTSModeOff
		}
		if p.EffectiveTTSMode() == TTSModeQwen && isCloneTTSVoice(p.TTSVoice) {
			if tm := strings.TrimSpace(p.TTSModel); tm == "" || strings.HasPrefix(strings.ToLower(tm), "cosyvoice-") {
				p.TTSModel = QwenAudioCloneTTSModel
			}
		}
	}
	return p
}

// ProviderPresets returns the local-service model templates shown when
// creating a new local profile (赛灵云端 is always built-in and pinned in profiles).
func ProviderPresets() []ProviderPreset {
	return []ProviderPreset{
		{
			ID:             "preset-realtime-qwen",
			Name:           QwenDefaultProfileName,
			Description:    "填入通义千问 API Key 即可使用实时语音 + CosyVoice 语音合成，其余参数已按默认填好",
			Kind:           ProviderRealtimeQwen,
			EndpointURL:    RealtimeURL,
			Model:          RealtimeModel,
			Dialect:        "qwen",
			TTSMode:        TTSModeQwen,
			TTSEndpointURL: TTSInferenceURL,
			TTSModel:       TTSModel,
			TTSVoice:       TTSVoice,
			NeedsAPIKey:    true,
		},
		{
			ID:          "preset-realtime-openai",
			Name:        "OpenAI 实时语音",
			Description: "更多协议 · OpenAI Realtime API 或兼容中转，原生低延迟端到端语音对话",
			Kind:        ProviderRealtimeOpenAI,
			EndpointURL: OpenAIRealtimeURL,
			Model:       OpenAIRealtimeMod,
			Dialect:     "openai",
			TTSMode:     TTSModeNative,
			TTSVoice:    OpenAITTSVoice,
			NeedsAPIKey: true,
		},
		{
			ID:          "preset-chat-openai",
			Name:        "通用文本模型",
			Description: "更多协议 · DeepSeek / Claude 中转 / OpenRouter / 本地 Ollama，支持识图、提醒工具与可选语音",
			Kind:        ProviderChatOpenAI,
			EndpointURL: "https://api.deepseek.com/v1",
			Model:       "deepseek-chat",
			TTSMode:     TTSModeOff,
			NeedsAPIKey: true,
		},
	}
}

// MaskAPIKey returns a masked preview like "sk-****1234" without revealing the secret.
func MaskAPIKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	n := len(runes)
	if n <= 4 {
		return "****"
	}
	if n <= 8 {
		return string(runes[:2]) + "****" + string(runes[n-2:])
	}
	prefix := 3
	if strings.HasPrefix(s, "sk-") && n >= 10 {
		prefix = 5
	}
	return string(runes[:prefix]) + "****" + string(runes[n-4:])
}

// IsCloudKind reports whether kind routes through cloud HTTP/WS proxying.
func (k ProviderKind) IsCloudKind() bool {
	return k == ProviderCloudOfficial
}

// IsLocalKind reports whether kind is a user-configurable local model protocol.
func (k ProviderKind) IsLocalKind() bool {
	switch k {
	case ProviderRealtimeQwen, ProviderRealtimeOpenAI, ProviderChatOpenAI:
		return true
	default:
		return false
	}
}

// SupportsVoiceInput reports whether this profile supports streaming microphone input.
func (p ProviderProfile) SupportsVoiceInput() bool {
	switch p.Kind {
	case ProviderCloudOfficial, ProviderRealtimeQwen, ProviderRealtimeOpenAI:
		return true
	case ProviderChatOpenAI:
		return strings.TrimSpace(p.STTEndpointURL) != "" || strings.TrimSpace(p.STTModel) != ""
	default:
		return false
	}
}

// SupportsTTS reports whether this profile synthesizes voice output.
func (p ProviderProfile) SupportsTTS() bool {
	switch p.Kind {
	case ProviderCloudOfficial:
		return true
	case ProviderRealtimeQwen, ProviderRealtimeOpenAI:
		return p.EffectiveTTSMode() != TTSModeOff
	case ProviderChatOpenAI:
		m := p.EffectiveTTSMode()
		return m == TTSModeOpenAI || m == TTSModeQwen
	default:
		return false
	}
}

// EffectiveTTSMode resolves the profile's TTS mode with sensible protocol defaults.
func (p ProviderProfile) EffectiveTTSMode() TTSMode {
	switch TTSMode(strings.ToLower(strings.TrimSpace(string(p.TTSMode)))) {
	case TTSModeNative:
		if p.Kind == ProviderChatOpenAI {
			return TTSModeOff
		}
		return TTSModeNative
	case TTSModeQwen:
		return TTSModeQwen
	case TTSModeOpenAI:
		return TTSModeOpenAI
	case TTSModeOff:
		return TTSModeOff
	default:
		switch p.Kind {
		case ProviderCloudOfficial:
			return TTSModeNative
		case ProviderRealtimeQwen:
			return TTSModeQwen
		case ProviderRealtimeOpenAI:
			return TTSModeNative
		default:
			return TTSModeOff
		}
	}
}

// Validate checks a ProviderProfile's fields and URLs before saving or activating.
func (p ProviderProfile) Validate(requireKey bool) error {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return errors.New("方案名称不能为空")
	}
	switch p.Kind {
	case ProviderCloudOfficial:
		return nil
	case ProviderRealtimeQwen, ProviderRealtimeOpenAI:
		if err := ValidateProviderURL(p.EndpointURL, "wss"); err != nil {
			return fmt.Errorf("Realtime WebSocket 地址无效: %w", err)
		}
		if strings.TrimSpace(p.Model) == "" {
			return errors.New("请填写模型名称")
		}
		if requireKey && strings.TrimSpace(p.APIKey) == "" && strings.TrimSpace(p.SecretRef) == "" {
			return errors.New("请填写 API Key")
		}
		if LooksLikePlaceholderAPIKey(p.APIKey) {
			return ErrPlaceholderAPIKey
		}
		mode := p.EffectiveTTSMode()
		if mode == TTSModeQwen && strings.TrimSpace(p.TTSEndpointURL) != "" {
			if err := ValidateProviderURL(p.TTSEndpointURL, "wss"); err != nil {
				return fmt.Errorf("Qwen TTS 地址无效: %w", err)
			}
		}
		if mode == TTSModeOpenAI && strings.TrimSpace(p.TTSEndpointURL) != "" {
			if err := ValidateProviderURL(p.TTSEndpointURL, "https"); err != nil {
				return fmt.Errorf("OpenAI TTS 地址无效: %w", err)
			}
		}
		return nil
	case ProviderChatOpenAI:
		if err := ValidateProviderURL(p.EndpointURL, "https"); err != nil {
			return fmt.Errorf("接口地址（Base URL）无效: %w", err)
		}
		if strings.TrimSpace(p.Model) == "" {
			return errors.New("请填写模型名称")
		}
		// Local Ollama / LM Studio on loopback/LAN may run without an API key.
		if requireKey && !endpointIsLocal(p.EndpointURL) && strings.TrimSpace(p.APIKey) == "" && strings.TrimSpace(p.SecretRef) == "" {
			return errors.New("公网接口需要填写 API Key")
		}
		if LooksLikePlaceholderAPIKey(p.APIKey) {
			return ErrPlaceholderAPIKey
		}
		mode := p.EffectiveTTSMode()
		if mode == TTSModeQwen && strings.TrimSpace(p.TTSEndpointURL) != "" {
			if err := ValidateProviderURL(p.TTSEndpointURL, "wss"); err != nil {
				return fmt.Errorf("Qwen TTS 地址无效: %w", err)
			}
		}
		if mode == TTSModeOpenAI && strings.TrimSpace(p.TTSEndpointURL) != "" {
			if err := ValidateProviderURL(p.TTSEndpointURL, "https"); err != nil {
				return fmt.Errorf("OpenAI TTS 地址无效: %w", err)
			}
		}
		if strings.TrimSpace(p.STTEndpointURL) != "" {
			if err := ValidateProviderURL(p.STTEndpointURL, "https"); err != nil {
				return fmt.Errorf("语音转写（STT）地址无效: %w", err)
			}
		}
		return nil
	default:
		return fmt.Errorf("不支持的 Provider 类型: %s", p.Kind)
	}
}

func endpointIsLocal(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return isLocalOrPrivateHost(u.Hostname())
}

// ToUserConfig converts a resolved local ProviderProfile (with API keys populated)
// into a session UConfig.
func (p ProviderProfile) ToUserConfig() (UConfig, error) {
	if p.Kind.IsCloudKind() {
		return UConfig{}, errors.New("cloud profile does not produce a local UConfig")
	}
	if err := p.Validate(true); err != nil {
		return UConfig{}, err
	}
	role := p.Role
	defRole := DefaultRole()
	if strings.TrimSpace(role.Name) == "" {
		role.Name = defRole.Name
	}
	if strings.TrimSpace(role.SystemPrompt) == "" {
		role.SystemPrompt = defRole.SystemPrompt
	}

	u := UConfig{
		SystemPrompt:       strings.TrimSpace(role.SystemPrompt),
		RoleName:           strings.TrimSpace(role.Name),
		UserPersona:        strings.TrimSpace(role.UserPersona),
		UserProfile:        UserProfile{Nickname: strings.TrimSpace(role.UserName)},
		Vad:                VadConfig{Provider: "server_vad"},
		Intent:             IntentConfig{Provider: "nointent"},
		MemoryMode:         "none",
		Memory:             MemoryConfig{Provider: "none"},
		Skin:               "default",
		SystemCapabilities: DefaultSystemCapabilities(),
	}

	apiKey := strings.TrimSpace(p.APIKey)
	ttsKey := strings.TrimSpace(p.TTSAPIKey)
	if ttsKey == "" {
		ttsKey = apiKey
	}
	sttKey := strings.TrimSpace(p.STTAPIKey)
	if sttKey == "" {
		sttKey = apiKey
	}

	ttsMode := p.EffectiveTTSMode()
	switch p.Kind {
	case ProviderRealtimeQwen, ProviderRealtimeOpenAI:
		dialect := strings.TrimSpace(p.Dialect)
		if dialect == "" {
			if p.Kind == ProviderRealtimeQwen {
				dialect = "qwen"
			} else {
				dialect = "openai"
			}
		}
		llmCfg := map[string]any{
			"url":     strings.TrimSpace(p.EndpointURL),
			"model":   strings.TrimSpace(p.Model),
			"api_key": apiKey,
			"dialect": dialect,
		}
		// Only an explicitly configured session voice goes into the realtime
		// session. TTSVoice belongs to the external TTS channel (CosyVoice /
		// OpenAI /audio/speech) and must never leak into session.update: the
		// qwen realtime endpoint answers "Voice 'longanyang' is not supported"
		// and the whole turn fails with no reply (R-01, 2026-12-27 retest).
		if v := strings.TrimSpace(p.SessionVoice); v != "" {
			llmCfg["voice"] = v
		}
		if stt := strings.TrimSpace(p.STTModel); stt != "" {
			llmCfg["transcription_model"] = stt
		}
		u.Llm = LlmConfig{
			Provider: "omni",
			Model:    strings.TrimSpace(p.Model),
			Config:   llmCfg,
		}
		switch ttsMode {
		case TTSModeNative:
			u.NativeAudio = true
		case TTSModeOff:
			u.NativeAudio = false
			u.Tts = TtsConfig{Provider: "off"}
		case TTSModeOpenAI:
			u.NativeAudio = false
			u.Tts = buildOpenAITTSConfig(p, ttsKey)
		default: // TTSModeQwen
			u.NativeAudio = false
			applyQwenTTSConfig(&u, p, ttsKey)
		}

	case ProviderChatOpenAI:
		llmCfg := map[string]any{
			"base_url": strings.TrimSpace(p.EndpointURL),
			"model":    strings.TrimSpace(p.Model),
			"api_key":  apiKey,
		}
		if len(p.ExtraHeaders) > 0 {
			headers := make(map[string]string, len(p.ExtraHeaders))
			for k, v := range p.ExtraHeaders {
				if kt := strings.TrimSpace(k); kt != "" {
					headers[kt] = strings.TrimSpace(v)
				}
			}
			if len(headers) > 0 {
				llmCfg["extra_headers"] = headers
			}
		}
		u.Llm = LlmConfig{
			Provider: "openai_chat",
			Model:    strings.TrimSpace(p.Model),
			Config:   llmCfg,
		}
		switch ttsMode {
		case TTSModeOpenAI:
			u.Tts = buildOpenAITTSConfig(p, ttsKey)
		case TTSModeQwen:
			applyQwenTTSConfig(&u, p, ttsKey)
		default:
			u.Tts = TtsConfig{Provider: "off"}
		}
		if strings.TrimSpace(p.STTEndpointURL) != "" || strings.TrimSpace(p.STTModel) != "" {
			sttEndpoint := strings.TrimSpace(p.STTEndpointURL)
			if sttEndpoint == "" {
				sttEndpoint = strings.TrimSpace(p.EndpointURL)
			}
			u.Asr = AsrConfig{
				Provider: "openai_whisper",
				Config: map[string]any{
					"base_url": sttEndpoint,
					"model":    fallback(p.STTModel, "whisper-1"),
					"api_key":  sttKey,
				},
			}
		}
	}
	return u, nil
}

// legacyCloneOnlyTTSModel is the CosyVoice model that only synthesizes cloned
// or designed voices. Longanyang and the other public system voices fail on
// it with "Invalid voice, SetVoice failed".
const legacyCloneOnlyTTSModel = "cosyvoice-v3.5-flash"

// isPublicQwenSystemVoice reports whether voice likely refers to one of the
// public Qwen system voices (short pinyin-style names such as "longanyang")
// rather than a cloned/designed voice id (those start with the model prefix
// such as "cosyvoice-v3-flash-xxx" or contain a timestamp suffix).
func isPublicQwenSystemVoice(voice string) bool {
	v := strings.ToLower(strings.TrimSpace(voice))
	if v == "" || v == TTSVoice {
		return true
	}
	if strings.HasPrefix(v, "cosyvoice-") || strings.Contains(v, "-clone-") || strings.Contains(v, "clone") {
		return false
	}
	return true
}

// isCloneTTSVoice reports whether voice is a DashScope Qwen-Audio cloned
// voice id (the voice-enrollment API prefixes it with the target model, e.g.
// "qwen-audio-3.1-tts-plus-alice-20261227..."), as opposed to a public
// CosyVoice system voice like "longanyang". Only the external TTS channel may
// use such a voice; it is never a realtime session voice (R-01).
func isCloneTTSVoice(voice string) bool {
	v := strings.ToLower(strings.TrimSpace(voice))
	return strings.HasPrefix(v, "qwen-audio-")
}

// qwenTTSModelForVoice picks the TTS model for a Qwen CosyVoice profile. A
// blank model or the clone-only v3.5 name paired with a public system voice
// falls back to TTSModel (cosyvoice-v3-flash), which lists those voices. A
// cloned Qwen-Audio voice (private qwen-audio-... prefix) always pairs with
// the clone target model (qwen-audio-3.1-tts-plus): CosyVoice models reject it.
func qwenTTSModelForVoice(model, voice string) string {
	m := strings.TrimSpace(model)
	if isCloneTTSVoice(voice) && (m == "" || strings.HasPrefix(strings.ToLower(m), "cosyvoice-")) {
		return QwenAudioCloneTTSModel
	}
	if m == "" {
		return TTSModel
	}
	if strings.EqualFold(m, legacyCloneOnlyTTSModel) && isPublicQwenSystemVoice(voice) {
		return TTSModel
	}
	return m
}

// CloneKey picks the API key that owns this profile's cloned voice: an
// explicit TTS API key wins, otherwise the main key.
func (p ProviderProfile) CloneKey() string {
	if k := strings.TrimSpace(p.TTSAPIKey); k != "" {
		return k
	}
	return strings.TrimSpace(p.APIKey)
}

// CloneKeyFingerprint is the non-reversible marker of the key that owns a
// profile's cloned voice (same scheme as appserver's keyFingerprint).
func CloneKeyFingerprint(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("amadeus-provider-key-fingerprint:" + k))
	return hex.EncodeToString(sum[:8])
}

// VoiceCloneKeyMismatch reports whether the stored clone was made with a key
// different from the one the profile currently carries (so the voice is
// likely unavailable until switched back).
func (p ProviderProfile) VoiceCloneKeyMismatch() bool {
	if p.VoiceClone == nil || strings.TrimSpace(p.VoiceClone.KeyFingerprint) == "" {
		return false
	}
	cur := CloneKeyFingerprint(p.CloneKey())
	return cur != "" && cur != p.VoiceClone.KeyFingerprint
}

// PlaceholderAPIKeyMessage is shown when someone pastes an example or
// placeholder key (like sk-ws-INVALID-TEST-KEY) and tries to save it.
const PlaceholderAPIKeyMessage = "这个 API Key 看起来是测试用的占位值（如 INVALID-TEST-KEY），请填写真实有效的 API Key"

// LooksLikePlaceholderAPIKey reports whether raw looks like an obviously fake
// example key rather than a real credential.
func LooksLikePlaceholderAPIKey(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) < 8 {
		return false
	}
	// Only unmistakably fake values: real keys are sk-<random> and may
	// contain "test" by chance (e.g. sk-qwen-test-key-1234), so plain
	// "test-key" is not treated as a placeholder.
	for _, marker := range []string{"invalid-test", "invalid_key", "invalid-key", "your-api-key", "your_api_key", "placeholder", "<your", "changeme", "sk-xxx", "sk-...", "dummy-key", "test-invalid"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func buildOpenAITTSConfig(p ProviderProfile, ttsKey string) TtsConfig {
	endpoint := strings.TrimSpace(p.TTSEndpointURL)
	if endpoint == "" {
		if p.Kind == ProviderChatOpenAI && strings.TrimSpace(p.EndpointURL) != "" {
			endpoint = strings.TrimSpace(p.EndpointURL)
		} else {
			endpoint = OpenAIChatBaseURL
		}
	}
	return TtsConfig{
		Provider: "openai_tts",
		Config: map[string]any{
			"base_url":    endpoint,
			"api_key":     ttsKey,
			"model":       fallback(p.TTSModel, OpenAITTSModel),
			"voice":       fallback(p.TTSVoice, OpenAITTSVoice),
			"sample_rate": TTSSampleRate,
			"format":      "pcm",
		},
	}
}

func applyQwenTTSConfig(u *UConfig, p ProviderProfile, ttsKey string) {
	hints := slices.Clone(p.LanguageHints)
	if len(hints) == 0 {
		hints = []string{"zh"}
	}
	hint := strings.TrimSpace(hints[0])
	translateTo := strings.TrimSpace(p.TranslateTo)
	if strings.EqualFold(translateTo, "off") || (isChinese(hint) && (translateTo == "" || isChinese(translateTo))) {
		translateTo = ""
	}
	u.Tts = TtsConfig{
		Provider: "qwen_audio_tts",
		Config: map[string]any{
			"api_key":        ttsKey,
			"voice":          fallback(p.TTSVoice, TTSVoice),
			"model":          qwenTTSModelForVoice(p.TTSModel, p.TTSVoice),
			"ws_url":         fallback(p.TTSEndpointURL, TTSInferenceURL),
			"sample_rate":    TTSSampleRate,
			"language_hints": hints,
			"format":         "pcm",
		},
	}
	if translateTo != "" {
		u.TTSLanguage = translateTo
		u.TranslateLLM = LlmConfig{
			Provider: "openai",
			Model:    TranslateModel,
			Config: map[string]any{
				"base_url": TranslateURL,
				"api_key":  ttsKey,
				"model":    TranslateModel,
			},
		}
	}
}
