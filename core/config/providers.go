package config

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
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

// SecretStore abstracts platform credential storage (NSGo cx.Secrets() in
// production, memory/file fallback in CLI and tests).
type SecretStore interface {
	Get(account string) (string, bool, error)
	Set(account, value string) error
	Delete(account string) error
}

// MemorySecretStore is an in-memory SecretStore for unit tests.
type MemorySecretStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{data: make(map[string]string)}
}

func (m *MemorySecretStore) Get(account string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[account]
	return v, ok, nil
}

func (m *MemorySecretStore) Set(account, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = make(map[string]string)
	}
	m.data[account] = value
	return nil
}

func (m *MemorySecretStore) Delete(account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, account)
	return nil
}

// FileSecretStore stores secrets in a 0600 JSON file when OS keychain/keystore
// is unavailable (e.g., headless Linux environments).
type FileSecretStore struct {
	Path string
	mu   sync.Mutex
}

func (f *FileSecretStore) readLocked() (map[string]string, error) {
	out := make(map[string]string)
	if strings.TrimSpace(f.Path) == "" {
		return out, errors.New("secret file path is empty")
	}
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (f *FileSecretStore) writeLocked(data map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return atomicWriteFile(f.Path, encoded, 0o600)
}

func (f *FileSecretStore) Get(account string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.readLocked()
	if err != nil {
		return "", false, err
	}
	v, ok := data[account]
	return v, ok, nil
}

func (f *FileSecretStore) Set(account, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.readLocked()
	if err != nil {
		return err
	}
	data[account] = value
	return f.writeLocked(data)
}

func (f *FileSecretStore) Delete(account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.readLocked()
	if err != nil {
		return err
	}
	if _, ok := data[account]; !ok {
		return nil
	}
	delete(data, account)
	return f.writeLocked(data)
}

// FallbackSecretStore tries Primary (e.g., OS keychain) first and transparently
// falls back to Secondary (e.g., 0600 file) if Primary fails.
type FallbackSecretStore struct {
	Primary   SecretStore
	Secondary SecretStore
}

func (s *FallbackSecretStore) Get(account string) (string, bool, error) {
	if s.Primary != nil {
		if val, ok, err := s.Primary.Get(account); err == nil && ok {
			return val, true, nil
		}
	}
	if s.Secondary != nil {
		return s.Secondary.Get(account)
	}
	return "", false, errors.New("no secret store configured")
}

func (s *FallbackSecretStore) Set(account, value string) error {
	if s.Primary != nil {
		if err := s.Primary.Set(account, value); err == nil {
			if s.Secondary != nil {
				_ = s.Secondary.Delete(account)
			}
			return nil
		}
	}
	if s.Secondary != nil {
		return s.Secondary.Set(account, value)
	}
	return errors.New("no secret store configured")
}

func (s *FallbackSecretStore) Delete(account string) error {
	var firstErr error
	if s.Primary != nil {
		if err := s.Primary.Delete(account); err != nil {
			firstErr = err
		}
	}
	if s.Secondary != nil {
		if err := s.Secondary.Delete(account); err == nil {
			return nil
		} else if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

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

// ProviderManagerOptions configures a ProviderManager.
type ProviderManagerOptions struct {
	// ProvidersPath is where providers.json is persisted. Defaults to
	// ~/.amadeus/providers.json when empty.
	ProvidersPath string
	// LegacyConfigPath is the optional legacy config.json path.
	LegacyConfigPath string
	// Secrets persists API keys securely (defaults to FileSecretStore next to providers.json).
	Secrets SecretStore
	// DefaultCloudManagerURL / DefaultCloudWSURL configure the built-in cloud_official profile.
	DefaultCloudManagerURL string
	DefaultCloudWSURL      string
	// InitialMode influences default active profile on first run ("auto" | "cloud" | "local").
	InitialMode string
}

// ProviderManager manages multi-protocol ProviderProfiles, resolves secrets
// from SecretStore, maintains backward compatibility with legacy config.json,
// and implements UserConfigProvider for local session execution.
type ProviderManager struct {
	providersPath string
	legacy        LocalConfigProvider
	secrets       SecretStore
	cloudMgrURL   string
	cloudWSURL    string

	mu       sync.RWMutex
	activeID string
	profiles []ProviderProfile
	skin     string
}

// NewProviderManager loads (or initializes) providers.json alongside legacy config.json.
func NewProviderManager(opts ProviderManagerOptions) (*ProviderManager, error) {
	provPath, err := resolveProvidersPath(opts.ProvidersPath, opts.LegacyConfigPath)
	if err != nil {
		return nil, err
	}
	secrets := opts.Secrets
	if secrets == nil {
		secrets = &FileSecretStore{Path: filepath.Join(filepath.Dir(provPath), "secrets.json")}
	}
	cloudMgr := strings.TrimRight(strings.TrimSpace(opts.DefaultCloudManagerURL), "/")
	if cloudMgr == "" {
		cloudMgr = "https://cyberspirit.io/xiaozhi"
	}
	cloudWS := strings.TrimSpace(opts.DefaultCloudWSURL)
	if cloudWS == "" {
		cloudWS = "wss://realtime.cyberspirit.io/xiaozhi/v1"
	}

	m := &ProviderManager{
		providersPath: provPath,
		legacy:        LocalConfigProvider{Path: opts.LegacyConfigPath},
		secrets:       secrets,
		cloudMgrURL:   cloudMgr,
		cloudWSURL:    cloudWS,
		skin:          "default",
	}
	if err := m.load(opts.InitialMode); err != nil {
		return nil, err
	}
	return m, nil
}

func resolveProvidersPath(explicit, legacyPath string) (string, error) {
	p := strings.TrimSpace(explicit)
	if p != "" {
		if strings.HasPrefix(p, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			return filepath.Join(home, p[2:]), nil
		}
		return p, nil
	}
	if strings.TrimSpace(legacyPath) != "" {
		resolved, err := (LocalConfigProvider{Path: legacyPath}).ResolvedPath()
		if err == nil && resolved != "" {
			return filepath.Join(filepath.Dir(resolved), "providers.json"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".amadeus", "providers.json"), nil
}

func (m *ProviderManager) builtinCloudProfile() ProviderProfile {
	return ProviderProfile{
		ID:         BuiltinCloudOfficialID,
		Name:       "赛灵云端",
		Kind:       ProviderCloudOfficial,
		ManagerURL: m.cloudMgrURL,
		WSURL:      m.cloudWSURL,
		Builtin:    true,
	}
}

func (m *ProviderManager) load(initialMode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var stored ProfilesFile
	fileExists := false
	if raw, err := os.ReadFile(m.providersPath); err == nil {
		fileExists = true
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &stored); err != nil {
				return fmt.Errorf("parse providers.json: %w", err)
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read providers.json: %w", err)
	}

	custom := make([]ProviderProfile, 0, len(stored.Profiles))
	for _, p := range stored.Profiles {
		if p.ID == "" || p.ID == BuiltinCloudOfficialID || p.ID == LegacyLocalProfileID {
			continue
		}
		if !p.Kind.IsLocalKind() {
			continue
		}
		// R-03: an example/placeholder key saved by an older build (for
		// example sk-ws-INVALID-TEST-KEY) must not come back as a selectable
		// profile. Older builds persisted the key in secrets.json under
		// SecretRef and left APIKey empty, so the check has to look at the
		// stored secret too. Validate only the key shape here so a real key
		// that merely went stale in the keychain is still listed.
		if p.LooksLikePlaceholder(m.secrets) {
			continue
		}
		p.Builtin = false
		p.ReadOnly = false
		p = ApplyProviderDefaults(p)
		custom = append(custom, p)
	}
	m.profiles = custom

	if fileExists && stored.ActiveID != "" {
		m.activeID = stored.ActiveID
	} else {
		mode := strings.ToLower(strings.TrimSpace(initialMode))
		if mode == "cloud" {
			m.activeID = BuiltinCloudOfficialID
		} else if _, ok := m.readLegacyProfileLocked(); ok {
			m.activeID = LegacyLocalProfileID
		} else {
			m.activeID = BuiltinCloudOfficialID
		}
	}

	// Ensure activeID points to an existing profile.
	if _, ok := m.findRawProfileLocked(m.activeID); !ok {
		m.activeID = BuiltinCloudOfficialID
	}
	return nil
}

// SetSecretStore swaps the backing SecretStore (e.g. once NSGo Scope is ready).
func (m *ProviderManager) SetSecretStore(store SecretStore) {
	if store == nil {
		return
	}
	m.mu.Lock()
	m.secrets = store
	m.mu.Unlock()
}

func (m *ProviderManager) readLegacyProfileLocked() (ProviderProfile, bool) {
	cfg, err := m.legacy.GetUserConfigWithContext(context.Background(), UserConfigRequest{
		DeviceID: "amadeus-nsgo",
		AgentID:  "local",
	})
	if err != nil {
		return ProviderProfile{}, false
	}
	if cfg.Skin != "" {
		m.skin = cfg.Skin
	}
	endpoint, _ := cfg.Llm.Config["url"].(string)
	apiKey, _ := cfg.Llm.Config["api_key"].(string)
	ttsURL, _ := cfg.Tts.Config["ws_url"].(string)
	ttsModel, _ := cfg.Tts.Config["model"].(string)
	ttsVoice, _ := cfg.Tts.Config["voice"].(string)
	var hints []string
	if rawHints, ok := cfg.Tts.Config["language_hints"].([]string); ok {
		hints = slices.Clone(rawHints)
	}
	return ProviderProfile{
		ID:             LegacyLocalProfileID,
		Name:           "本地配置 (config.json)",
		Kind:           ProviderRealtimeQwen,
		EndpointURL:    endpoint,
		Model:          cfg.Llm.Model,
		Dialect:        "qwen",
		APIKey:         apiKey,
		TTSMode:        TTSModeQwen,
		TTSEndpointURL: ttsURL,
		TTSModel:       ttsModel,
		TTSVoice:       ttsVoice,
		TranslateTo:    cfg.TTSLanguage,
		LanguageHints:  hints,
		Role: Role{
			Name:         cfg.RoleName,
			SystemPrompt: cfg.SystemPrompt,
			UserName:     cfg.UserProfile.Nickname,
			UserPersona:  cfg.UserPersona,
		},
		Builtin:  true,
		ReadOnly: true,
	}, true
}

func (m *ProviderManager) allRawProfilesLocked() []ProviderProfile {
	out := make([]ProviderProfile, 0, len(m.profiles)+2)
	out = append(out, m.builtinCloudProfile())
	if legacy, ok := m.readLegacyProfileLocked(); ok {
		out = append(out, legacy)
	}
	out = append(out, m.profiles...)
	return out
}

func (m *ProviderManager) findRawProfileLocked(id string) (ProviderProfile, bool) {
	for _, p := range m.allRawProfilesLocked() {
		if p.ID == id {
			return p, true
		}
	}
	return ProviderProfile{}, false
}

func (m *ProviderManager) resolveSecrets(p ProviderProfile) ProviderProfile {
	if p.Kind.IsCloudKind() || p.ID == LegacyLocalProfileID {
		return p
	}
	if p.VoiceCloneRegion == "" {
		p.VoiceCloneRegion = strings.ToLower(strings.TrimSpace(p.LegacyRegion))
	}
	m.mu.RLock()
	secrets := m.secrets
	m.mu.RUnlock()
	if secrets == nil {
		return p
	}
	if p.APIKey == "" && p.SecretRef != "" {
		if val, ok, err := secrets.Get(p.SecretRef); err == nil && ok {
			p.APIKey = val
		}
	}
	if p.TTSAPIKey == "" && p.TTSSecretRef != "" {
		if val, ok, err := secrets.Get(p.TTSSecretRef); err == nil && ok {
			p.TTSAPIKey = val
		}
	}
	if p.STTAPIKey == "" && p.STTSecretRef != "" {
		if val, ok, err := secrets.Get(p.STTSecretRef); err == nil && ok {
			p.STTAPIKey = val
		}
	}
	return p
}

// LooksLikePlaceholder reports whether the profile's API key — the inline
// APIKey or, when that is empty, the value stored under SecretRef — looks
// like an example/placeholder credential. R-03: profiles persisted by older
// builds keep the key only in secrets.json, so load/Activate must resolve the
// reference before deciding.
func (p ProviderProfile) LooksLikePlaceholder(secrets SecretStore) bool {
	if LooksLikePlaceholderAPIKey(p.APIKey) {
		return true
	}
	if strings.TrimSpace(p.APIKey) == "" && strings.TrimSpace(p.SecretRef) != "" && secrets != nil {
		if val, ok, err := secrets.Get(p.SecretRef); err == nil && ok {
			return LooksLikePlaceholderAPIKey(val)
		}
	}
	return false
}

// ToView builds a secret-safe view of a profile (resolving its secrets).
func (m *ProviderManager) ToView(p ProviderProfile) ProviderProfileView {
	return m.viewOf(m.resolveSecrets(p))
}

// viewOf builds the secret-safe view of an already-resolved profile.
func (m *ProviderManager) viewOf(resolved ProviderProfile) ProviderProfileView {
	apiKey := strings.TrimSpace(resolved.APIKey)
	ttsKey := strings.TrimSpace(resolved.TTSAPIKey)
	sttKey := strings.TrimSpace(resolved.STTAPIKey)
	var clone *VoiceCloneInfo
	if resolved.VoiceClone != nil {
		v := *resolved.VoiceClone
		clone = &v
	}
	effectiveModel := strings.TrimSpace(resolved.TTSModel)
	if resolved.EffectiveTTSMode() == TTSModeQwen {
		effectiveModel = qwenTTSModelForVoice(resolved.TTSModel, resolved.TTSVoice)
	}
	return ProviderProfileView{
		ID:                    resolved.ID,
		Name:                  resolved.Name,
		Kind:                  resolved.Kind,
		ManagerURL:            resolved.ManagerURL,
		WSURL:                 resolved.WSURL,
		EndpointURL:           resolved.EndpointURL,
		Model:                 resolved.Model,
		Dialect:               resolved.Dialect,
		HasAPIKey:             apiKey != "",
		APIKeyMasked:          MaskAPIKey(apiKey),
		TTSMode:               resolved.EffectiveTTSMode(),
		TTSEndpointURL:        resolved.TTSEndpointURL,
		TTSModel:              resolved.TTSModel,
		TTSVoice:              resolved.TTSVoice,
		HasTTSAPIKey:          ttsKey != "",
		TTSAPIKeyMasked:       MaskAPIKey(ttsKey),
		STTModel:              resolved.STTModel,
		STTEndpointURL:        resolved.STTEndpointURL,
		HasSTTAPIKey:          sttKey != "",
		SessionVoice:          resolved.SessionVoice,
		VoiceClone:            clone,
		VoiceCloneRegion:      resolved.VoiceCloneRegion,
		VoiceCloneKeyMismatch: resolved.VoiceCloneKeyMismatch(),
		TTSEffectiveModel:     effectiveModel,
		TranslateTo:           resolved.TranslateTo,
		LanguageHints:         slices.Clone(resolved.LanguageHints),
		Role:                  resolved.Role,
		ExtraHeaders:          cloneStringMap(resolved.ExtraHeaders),
		Builtin:               resolved.Builtin,
		ReadOnly:              resolved.ReadOnly,
		IsCloud:               resolved.Kind.IsCloudKind(),
		SupportsVoiceInput:    resolved.SupportsVoiceInput(),
		SupportsTTS:           resolved.SupportsTTS(),
	}
}

// ActiveID returns the currently active profile ID.
func (m *ProviderManager) ActiveID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeID
}

// ActiveProfile returns the active profile with secrets resolved into memory.
func (m *ProviderManager) ActiveProfile() ProviderProfile {
	m.mu.RLock()
	p, ok := m.findRawProfileLocked(m.activeID)
	if !ok {
		p = m.builtinCloudProfile()
	}
	m.mu.RUnlock()
	return m.resolveSecrets(p)
}

// GetResolved returns a profile by ID with secrets resolved into memory.
func (m *ProviderManager) GetResolved(id string) (ProviderProfile, bool) {
	m.mu.RLock()
	p, ok := m.findRawProfileLocked(strings.TrimSpace(id))
	m.mu.RUnlock()
	if !ok {
		return ProviderProfile{}, false
	}
	return m.resolveSecrets(p), true
}

// ListViews returns all profiles in safe view form plus the active ID.
func (m *ProviderManager) ListViews() (activeID string, views []ProviderProfileView) {
	m.mu.RLock()
	activeID = m.activeID
	raw := m.allRawProfilesLocked()
	m.mu.RUnlock()

	views = make([]ProviderProfileView, 0, len(raw))
	for _, p := range raw {
		views = append(views, m.ToView(p))
	}
	return activeID, views
}

// Presets returns the built-in local model UI templates.
func (m *ProviderManager) Presets() []ProviderPreset {
	return ProviderPresets()
}

// UpsertOptions controls optional key clearing when updating an existing profile.
type UpsertOptions struct {
	ClearAPIKey    bool
	ClearTTSAPIKey bool
	ClearSTTAPIKey bool
}

// Upsert creates or updates a custom local ProviderProfile. Plaintext API keys
// are saved into SecretStore and stripped before writing providers.json.
func (m *ProviderManager) Upsert(in ProviderProfile, opts UpsertOptions) (ProviderProfileView, error) {
	id := strings.TrimSpace(in.ID)
	if id == BuiltinCloudOfficialID || id == LegacyLocalProfileID {
		return ProviderProfileView{}, errors.New("内置或旧版 config.json 方案不可直接编辑，请复制新建")
	}
	in.Kind = ProviderKind(strings.ToLower(strings.TrimSpace(string(in.Kind))))
	if in.Kind == ProviderCloudOfficial {
		return ProviderProfileView{}, errors.New("赛灵云端为内置方案，无需重复创建")
	}
	if !in.Kind.IsLocalKind() {
		return ProviderProfileView{}, fmt.Errorf("不支持的本地模型协议类型: %s", in.Kind)
	}
	// Remember whether the caller supplied an ID: a keyless save without one
	// may update an existing same-name profile below instead of creating a
	// duplicate.
	idGiven := id != ""
	in.Name = strings.TrimSpace(in.Name)
	in.ManagerURL = strings.TrimRight(strings.TrimSpace(in.ManagerURL), "/")
	in.WSURL = strings.TrimSpace(in.WSURL)
	in.EndpointURL = strings.TrimSpace(in.EndpointURL)
	in.Model = strings.TrimSpace(in.Model)
	in.Dialect = strings.TrimSpace(in.Dialect)
	in.TTSMode = TTSMode(strings.ToLower(strings.TrimSpace(string(in.TTSMode))))
	in.TTSEndpointURL = strings.TrimSpace(in.TTSEndpointURL)
	in.TTSModel = strings.TrimSpace(in.TTSModel)
	in.TTSVoice = strings.TrimSpace(in.TTSVoice)
	in.STTEndpointURL = strings.TrimSpace(in.STTEndpointURL)
	in.STTModel = strings.TrimSpace(in.STTModel)
	in.TranslateTo = strings.TrimSpace(in.TranslateTo)
	in.VoiceCloneRegion = strings.ToLower(strings.TrimSpace(in.VoiceCloneRegion))
	in.LegacyRegion = ""
	in.SessionVoice = strings.TrimSpace(in.SessionVoice)
	if in.VoiceClone != nil {
		vc := *in.VoiceClone
		vc.VoiceID = strings.TrimSpace(vc.VoiceID)
		vc.Name = strings.TrimSpace(vc.Name)
		vc.KeyFingerprint = ""
		vc.CreatedAt = ""
		if vc.VoiceID == "" {
			in.VoiceClone = nil
		} else {
			in.VoiceClone = &vc
		}
	}
	in.Builtin = false
	in.ReadOnly = false
	in = ApplyProviderDefaults(in)

	m.mu.Lock()
	defer m.mu.Unlock()

	existingIdx := -1
	var existing ProviderProfile
	for i, p := range m.profiles {
		if p.ID == id {
			existingIdx = i
			existing = p
			break
		}
	}
	if !idGiven {
		// Saving a draft whose key came back without an ID (e.g. the page
		// re-rendered after "保存并启用" + hot-switch reload, or a double
		// click) must update the profile it created instead of piling up a
		// second copy with the same name and kind. An explicit ID (including
		// one that matches nothing, as "复制为新方案" does) still creates a
		// fresh profile.
		for i, p := range m.profiles {
			if p.Kind == in.Kind && strings.EqualFold(strings.TrimSpace(p.Name), in.Name) {
				existingIdx = i
				existing = p
				id = p.ID
				in.ID = p.ID
				break
			}
		}
	}
	if id == "" {
		id = newProfileID()
		in.ID = id
	}
	// The key fingerprint / creation time of a cloned voice are owned by the
	// server (ApplyVoiceClone); a client-saved draft carries the voice id but
	// never the fingerprint, so keep the existing values (or stamp them now
	// when the profile already has a key). A copy (new ID) does not inherit
	// the original's fingerprint: it gets its own stamp or none.
	stampCloneFingerprint := false
	if in.VoiceClone != nil {
		vc := *in.VoiceClone
		if existingIdx >= 0 && existing.VoiceClone != nil && strings.TrimSpace(existing.VoiceClone.VoiceID) == vc.VoiceID {
			vc.KeyFingerprint = existing.VoiceClone.KeyFingerprint
			vc.CreatedAt = existing.VoiceClone.CreatedAt
			if vc.PreviousVoice == "" && strings.TrimSpace(existing.TTSVoice) != vc.VoiceID && strings.TrimSpace(existing.TTSVoice) != "" {
				vc.PreviousVoice = existing.TTSVoice
			}
		} else if vc.KeyFingerprint == "" {
			if key := strings.TrimSpace(in.TTSAPIKey); key != "" {
				vc.KeyFingerprint = CloneKeyFingerprint(key)
			} else if existingIdx < 0 || existing.VoiceClone == nil || strings.TrimSpace(existing.VoiceClone.VoiceID) != vc.VoiceID {
				// A brand-new profile saved together with a draft clone: it
				// gets its fingerprint once the main key is known (below).
				stampCloneFingerprint = true
			}
			vc.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		}
		in.VoiceClone = &vc
	}

	// Preserve existing secret refs unless cleared or replaced.
	in.SecretRef = existing.SecretRef
	in.TTSSecretRef = existing.TTSSecretRef
	in.STTSecretRef = existing.STTSecretRef

	apiKey := strings.TrimSpace(in.APIKey)
	ttsKey := strings.TrimSpace(in.TTSAPIKey)
	sttKey := strings.TrimSpace(in.STTAPIKey)

	if opts.ClearAPIKey {
		in.SecretRef = ""
		apiKey = ""
	}
	if opts.ClearTTSAPIKey {
		in.TTSSecretRef = ""
		ttsKey = ""
	}
	if opts.ClearSTTAPIKey {
		in.STTSecretRef = ""
		sttKey = ""
	}

	if stampCloneFingerprint && in.VoiceClone != nil {
		vc := *in.VoiceClone
		cloneKey := in.CloneKey()
		if cloneKey == "" && m.secrets != nil {
			if in.TTSSecretRef != "" {
				if v, ok, err := m.secrets.Get(in.TTSSecretRef); err == nil && ok {
					cloneKey = strings.TrimSpace(v)
				}
			}
			if cloneKey == "" && in.SecretRef != "" {
				if v, ok, err := m.secrets.Get(in.SecretRef); err == nil && ok {
					cloneKey = strings.TrimSpace(v)
				}
			}
		}
		if fp := CloneKeyFingerprint(cloneKey); fp != "" {
			vc.KeyFingerprint = fp
			in.VoiceClone = &vc
		}
	}

	// Validate with effective key presence before touching secrets or disk.
	check := in
	check.APIKey = apiKey
	if apiKey == "" && check.SecretRef != "" && m.secrets != nil {
		if v, ok, err := m.secrets.Get(check.SecretRef); err == nil && ok {
			check.APIKey = v
		}
	}
	if err := check.Validate(true); err != nil {
		return ProviderProfileView{}, err
	}

	// Store/delete secrets in SecretStore.
	if m.secrets != nil {
		if opts.ClearAPIKey && existing.SecretRef != "" {
			_ = m.secrets.Delete(existing.SecretRef)
		} else if apiKey != "" {
			ref := "provider:" + id + ":apiKey"
			if err := m.secrets.Set(ref, apiKey); err != nil {
				return ProviderProfileView{}, fmt.Errorf("保存 API Key 失败: %w", err)
			}
			in.SecretRef = ref
		}

		if opts.ClearTTSAPIKey && existing.TTSSecretRef != "" {
			_ = m.secrets.Delete(existing.TTSSecretRef)
		} else if ttsKey != "" {
			ref := "provider:" + id + ":ttsApiKey"
			if err := m.secrets.Set(ref, ttsKey); err != nil {
				return ProviderProfileView{}, fmt.Errorf("保存 TTS API Key 失败: %w", err)
			}
			in.TTSSecretRef = ref
		}

		if opts.ClearSTTAPIKey && existing.STTSecretRef != "" {
			_ = m.secrets.Delete(existing.STTSecretRef)
		} else if sttKey != "" {
			ref := "provider:" + id + ":sttApiKey"
			if err := m.secrets.Set(ref, sttKey); err != nil {
				return ProviderProfileView{}, fmt.Errorf("保存 STT API Key 失败: %w", err)
			}
			in.STTSecretRef = ref
		}
	}

	// Strip plaintext secrets before persisting providers.json.
	persisted := in
	persisted.APIKey = ""
	persisted.TTSAPIKey = ""
	persisted.STTAPIKey = ""

	prevProfiles := slices.Clone(m.profiles)
	if existingIdx >= 0 {
		m.profiles[existingIdx] = persisted
	} else {
		m.profiles = append(m.profiles, persisted)
	}
	if err := m.saveLocked(); err != nil {
		m.profiles = prevProfiles
		return ProviderProfileView{}, fmt.Errorf("保存 providers.json 失败: %w", err)
	}

	// Build view with resolved secrets outside lock? We hold m.mu; resolve inline.
	resolved := persisted
	resolved.APIKey = apiKey
	if resolved.APIKey == "" && resolved.SecretRef != "" && m.secrets != nil {
		if v, ok, err := m.secrets.Get(resolved.SecretRef); err == nil && ok {
			resolved.APIKey = v
		}
	}
	resolved.TTSAPIKey = ttsKey
	if resolved.TTSAPIKey == "" && resolved.TTSSecretRef != "" && m.secrets != nil {
		if v, ok, err := m.secrets.Get(resolved.TTSSecretRef); err == nil && ok {
			resolved.TTSAPIKey = v
		}
	}
	resolved.STTAPIKey = sttKey
	if resolved.STTAPIKey == "" && resolved.STTSecretRef != "" && m.secrets != nil {
		if v, ok, err := m.secrets.Get(resolved.STTSecretRef); err == nil && ok {
			resolved.STTAPIKey = v
		}
	}

	return m.viewOf(resolved), nil
}

// Delete removes a custom ProviderProfile and its stored secrets.
func (m *ProviderManager) Delete(id string) (activeChanged bool, err error) {
	id = strings.TrimSpace(id)
	if id == BuiltinCloudOfficialID || id == LegacyLocalProfileID {
		return false, errors.New("内置方案不可删除")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i, p := range m.profiles {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, os.ErrNotExist
	}
	target := m.profiles[idx]
	prevProfiles := slices.Clone(m.profiles)
	prevActive := m.activeID

	m.profiles = append(m.profiles[:idx], m.profiles[idx+1:]...)
	if m.activeID == id {
		m.activeID = BuiltinCloudOfficialID
		activeChanged = true
	}
	if err := m.saveLocked(); err != nil {
		m.profiles = prevProfiles
		m.activeID = prevActive
		return false, fmt.Errorf("保存 providers.json 失败: %w", err)
	}
	if m.secrets != nil {
		for _, ref := range []string{target.SecretRef, target.TTSSecretRef, target.STTSecretRef} {
			if ref != "" {
				_ = m.secrets.Delete(ref)
			}
		}
	}
	return activeChanged, nil
}

// Activate switches the active provider profile and persists the selection.
func (m *ProviderManager) Activate(id string) (ProviderProfile, error) {
	id = strings.TrimSpace(id)
	m.mu.Lock()
	p, ok := m.findRawProfileLocked(id)
	if !ok {
		m.mu.Unlock()
		return ProviderProfile{}, fmt.Errorf("未找到方案 %q", id)
	}
	// R-03: a profile whose stored key is an example/placeholder value must
	// not be activatable, even if it was loaded before the secret existed.
	if p.LooksLikePlaceholder(m.secrets) {
		m.mu.Unlock()
		return ProviderProfile{}, ErrPlaceholderAPIKey
	}
	prev := m.activeID
	m.activeID = id
	if err := m.saveLocked(); err != nil {
		m.activeID = prev
		m.mu.Unlock()
		return ProviderProfile{}, fmt.Errorf("保存激活方案失败: %w", err)
	}
	m.mu.Unlock()
	return m.resolveSecrets(p), nil
}

// GetUserConfigWithContext implements UserConfigProvider for the active local profile.
func (m *ProviderManager) GetUserConfigWithContext(ctx context.Context, req UserConfigRequest) (UConfig, error) {
	if err := ctx.Err(); err != nil {
		return UConfig{}, err
	}
	active := m.ActiveProfile()
	if active.Kind.IsCloudKind() {
		return UConfig{}, errors.New("当前激活方案为云端模式，无本地模型配置")
	}
	if active.ID == LegacyLocalProfileID {
		return m.legacy.GetUserConfigWithContext(ctx, req)
	}
	cfg, err := active.ToUserConfig()
	if err != nil {
		return UConfig{}, err
	}
	m.mu.RLock()
	skin := m.skin
	m.mu.RUnlock()
	if skin != "" {
		cfg.Skin = skin
	}
	return cfg, nil
}

// SaveSkin persists skin preference (delegates to legacy config.json if present).
func (m *ProviderManager) SaveSkin(skin string) error {
	normalized, err := NormalizeSkin(skin)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.skin = normalized
	m.mu.Unlock()
	if path, err := m.legacy.ResolvedPath(); err == nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return m.legacy.SaveSkin(normalized)
		}
	}
	return nil
}

func (m *ProviderManager) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.providersPath), 0o700); err != nil {
		return err
	}
	payload := ProfilesFile{
		Version:  ProvidersVersion,
		ActiveID: m.activeID,
		Profiles: m.profiles,
	}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return atomicWriteFile(m.providersPath, encoded, 0o600)
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".amadeus-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func newProfileID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "p-" + hex.EncodeToString(b[:])
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ---------------------------------------------------------------- cloned voice

// ApplyVoiceClone records a successful DashScope clone on the profile and
// switches the profile to it: TTSVoice = voiceID, TTSModel = targetModel
// (default QwenAudioCloneTTSModel), TTSMode = qwen_tts. The profile's previous
// TTS voice/model/mode are kept in VoiceClone.Previous* so 「换回默认音色」
// (ClearVoiceClone) restores them. Only this machine's per-user
// ~/.amadeus/providers.json is written; the voice id is never shared.
//
// With create=true a missing profile is created first as a realtime_qwen
// profile named `name` (the key comes from secretRef via the manager's
// secret store, i.e. the profile was saved earlier in this manager).
func (m *ProviderManager) ApplyVoiceClone(profileID, name, voiceID, targetModel, region string, create bool) (ProviderProfileView, error) {
	profileID = strings.TrimSpace(profileID)
	voiceID = strings.TrimSpace(voiceID)
	name = strings.TrimSpace(name)
	if voiceID == "" {
		return ProviderProfileView{}, errors.New("voiceId 不能为空")
	}
	targetModel = strings.TrimSpace(targetModel)
	if targetModel == "" {
		targetModel = QwenAudioCloneTTSModel
	}
	region = strings.ToLower(strings.TrimSpace(region))
	if region == "" {
		region = QwenAudioCloneRegionDefault
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i, p := range m.profiles {
		if p.ID == profileID {
			idx = i
			break
		}
	}
	var next ProviderProfile
	if idx < 0 {
		if !create {
			return ProviderProfileView{}, fmt.Errorf("方案 %q 不存在", profileID)
		}
		next = ProviderProfile{ID: profileID, Kind: ProviderRealtimeQwen, Name: name}
		if next.ID == "" {
			next.ID = newProfileID()
		}
		if next.ID == BuiltinCloudOfficialID || next.ID == LegacyLocalProfileID {
			return ProviderProfileView{}, errors.New("内置方案不支持克隆音色")
		}
		if _, dup := m.findRawProfileLocked(next.ID); dup {
			return ProviderProfileView{}, errors.New("方案 ID 冲突，请换一个 ID")
		}
		if next.Name == "" {
			next.Name = QwenDefaultProfileName
		}
		next.TTSMode = TTSModeQwen
		next = ApplyProviderDefaults(next)
	} else {
		next = m.profiles[idx]
	}
	if !next.Kind.IsLocalKind() {
		return ProviderProfileView{}, fmt.Errorf("%s 方案不支持千问克隆音色", next.Kind)
	}
	// The clone voice is owned by this profile's key (explicit TTS key wins,
	// otherwise the main key, both possibly behind a secretRef).
	resolvedKey := strings.TrimSpace(next.TTSAPIKey)
	if resolvedKey == "" {
		resolvedKey = strings.TrimSpace(next.APIKey)
	}
	if resolvedKey == "" && m.secrets != nil {
		if next.TTSSecretRef != "" {
			if v, ok, err := m.secrets.Get(next.TTSSecretRef); err == nil && ok {
				resolvedKey = strings.TrimSpace(v)
			}
		}
		if resolvedKey == "" && next.SecretRef != "" {
			if v, ok, err := m.secrets.Get(next.SecretRef); err == nil && ok {
				resolvedKey = strings.TrimSpace(v)
			}
		}
	}
	if resolvedKey == "" {
		return ProviderProfileView{}, errors.New("该方案没有保存千问 API Key，请先填写并保存 API Key 后再克隆音色")
	}
	if LooksLikePlaceholderAPIKey(resolvedKey) {
		return ProviderProfileView{}, ErrPlaceholderAPIKey
	}

	prev := next.VoiceClone
	if prev == nil || strings.TrimSpace(prev.VoiceID) == "" {
		prev = &VoiceCloneInfo{}
	}
	// Keep the very first pre-clone voice so switching back restores the
	// user's original choice even after several clones.
	if strings.TrimSpace(prev.PreviousVoice) == "" && strings.TrimSpace(prev.PreviousModel) == "" && prev.PreviousTTSMode == "" {
		prev.PreviousVoice = strings.TrimSpace(next.TTSVoice)
		prev.PreviousModel = strings.TrimSpace(next.TTSModel)
		prev.PreviousTTSMode = next.EffectiveTTSMode()
	}
	clone := *prev
	clone.VoiceID = voiceID
	clone.Name = name
	clone.TargetModel = targetModel
	clone.Region = region
	clone.KeyFingerprint = CloneKeyFingerprint(resolvedKey)
	clone.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	next.TTSMode = TTSModeQwen
	next.TTSModel = clone.TargetModel
	next.TTSVoice = voiceID
	next.VoiceClone = &clone
	next.VoiceCloneRegion = region
	next.LegacyRegion = ""

	prevProfiles := slices.Clone(m.profiles)
	if idx >= 0 {
		m.profiles[idx] = next
	} else {
		m.profiles = append(m.profiles, next)
	}
	if err := m.saveLocked(); err != nil {
		m.profiles = prevProfiles
		return ProviderProfileView{}, fmt.Errorf("保存 providers.json 失败: %w", err)
	}
	resolved := next
	resolved.APIKey = resolvedKey
	if resolved.TTSSecretRef != "" && m.secrets != nil {
		if v, ok, err := m.secrets.Get(resolved.TTSSecretRef); err == nil && ok {
			resolved.TTSAPIKey = v
		}
	}
	return m.viewOf(resolved), nil
}

// ClearVoiceClone switches a profile back to its pre-clone TTS voice
// (「换回默认音色」). The remembered clone itself is kept in VoiceClone so the
// user can switch to it again without re-cloning; pass forget=true to also
// drop the remembered voice (after deleting it on DashScope). The key
// fingerprint is dropped together with the voice so a switched-back profile
// never flags a key mismatch. No other provider or user is touched.
func (m *ProviderManager) ClearVoiceClone(profileID string, forget bool) (ProviderProfileView, error) {
	profileID = strings.TrimSpace(profileID)
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := -1
	for i, p := range m.profiles {
		if p.ID == profileID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ProviderProfileView{}, fmt.Errorf("方案 %q 不存在", profileID)
	}
	next := m.profiles[idx]
	clone := next.VoiceClone
	if clone == nil {
		// Nothing remembered: fall back to the public default CosyVoice TTS.
		next.TTSVoice = TTSVoice
		next.TTSModel = TTSModel
		next.TTSMode = TTSModeQwen
	} else {
		if v := strings.TrimSpace(clone.PreviousVoice); v != "" {
			next.TTSVoice = v
		} else {
			next.TTSVoice = TTSVoice
		}
		if mdl := strings.TrimSpace(clone.PreviousModel); mdl != "" {
			next.TTSModel = mdl
		} else {
			next.TTSModel = TTSModel
		}
		if clone.PreviousTTSMode != "" {
			next.TTSMode = clone.PreviousTTSMode
		} else {
			next.TTSMode = TTSModeQwen
		}
		if !forget {
			kept := *clone
			kept.KeyFingerprint = ""
			next.VoiceClone = &kept
		} else {
			next.VoiceClone = nil
		}
	}
	prevProfiles := slices.Clone(m.profiles)
	m.profiles[idx] = next
	if err := m.saveLocked(); err != nil {
		m.profiles = prevProfiles
		return ProviderProfileView{}, fmt.Errorf("保存 providers.json 失败: %w", err)
	}
	resolved := next
	if v, ok := m.lookupSecretLocked(next.SecretRef); ok && strings.TrimSpace(resolved.APIKey) == "" {
		resolved.APIKey = v
	}
	if v, ok := m.lookupSecretLocked(next.TTSSecretRef); ok && strings.TrimSpace(resolved.TTSAPIKey) == "" {
		resolved.TTSAPIKey = v
	}
	if v, ok := m.lookupSecretLocked(next.STTSecretRef); ok && strings.TrimSpace(resolved.STTAPIKey) == "" {
		resolved.STTAPIKey = v
	}
	return m.viewOf(resolved), nil
}

func (m *ProviderManager) lookupSecretLocked(ref string) (string, bool) {
	if m.secrets == nil || strings.TrimSpace(ref) == "" {
		return "", false
	}
	if v, ok, err := m.secrets.Get(ref); err == nil && ok {
		return strings.TrimSpace(v), true
	}
	return "", false
}

// TTSConfigForProfile returns the qwen_audio_tts provider config map for a
// profile (the same shape applyQwenTTSConfig builds, plus "region"), or nil
// when the profile does not use the Qwen external TTS. The voice-clone
// endpoints reuse the profile's API key, region, workspace and language hints
// from this map.
func (m *ProviderManager) TTSConfigForProfile(id string) map[string]any {
	p, ok := m.GetResolved(strings.TrimSpace(id))
	if !ok || p.Kind.IsCloudKind() || p.ID == LegacyLocalProfileID {
		return nil
	}
	if p.EffectiveTTSMode() != TTSModeQwen {
		return nil
	}
	u := UConfig{}
	ttsKey := strings.TrimSpace(p.TTSAPIKey)
	if ttsKey == "" {
		ttsKey = strings.TrimSpace(p.APIKey)
	}
	applyQwenTTSConfig(&u, p, ttsKey)
	cfg := u.Tts.Config
	if p.VoiceCloneRegion != "" {
		cfg["region"] = p.VoiceCloneRegion
	} else {
		cfg["region"] = QwenAudioCloneRegionDefault
	}
	return cfg
}
