// Package config maps the single-user P1 JSON file to session provider settings.
package config

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// TTSModel is the default TTS model. It has to accept system voices:
// cosyvoice-v3.5-flash (like v3.5-plus) only synthesizes cloned or designed
// voices, so with the public "longanyang" voice it fails with "Invalid voice,
// SetVoice failed". cosyvoice-v3-flash is the model whose system voice list
// longanyang comes from.
const TTSModel = "cosyvoice-v3-flash"

const (
	RealtimeURL     = "wss://maas.qianwenaiapi.com/api-ws/v1/realtime"
	RealtimeModel   = "qwen3.8-omni-flash-realtime"
	TranslateURL    = "https://maas.qianwenaiapi.com/compatible-mode/v1/chat/completions"
	TranslateModel  = "qwen-mt-flash"
	TTSInferenceURL = "wss://cn-beijing.maas.qianwenaiapi.com/api-ws/v1/inference"
	TTSVoice        = "longanyang"
	TTSSampleRate   = 24000
)

type Role struct {
	Name         string `json:"name"`
	SystemPrompt string `json:"systemPrompt"`
	UserName     string `json:"userName"`
	UserPersona  string `json:"userPersona,omitempty"`
}

type Qwen struct {
	RealtimeURL        string   `json:"realtimeURL"`
	RealtimeModel      string   `json:"realtimeModel"`
	TranscriptionModel string   `json:"transcriptionModel,omitempty"`
	TranslateURL       string   `json:"translateURL"`
	TranslateModel     string   `json:"translateModel"`
	TTSInferenceURL    string   `json:"ttsInferenceURL"`
	TTSModel           string   `json:"ttsModel"`
	TTSVoice           string   `json:"ttsVoice"`
	LanguageHints      []string `json:"languageHints"`
	TranslateTo        string   `json:"translateTo,omitempty"`
}

type File struct {
	APIKey             string              `json:"apiKey"`
	Qwen               Qwen                `json:"qwen"`
	Role               Role                `json:"role"`
	HistoryPath        string              `json:"historyPath,omitempty"`
	Skin               string              `json:"skin,omitempty"`
	SystemCapabilities *SystemCapabilities `json:"systemCapabilities,omitempty"`
}

type UserConfigProvider interface {
	GetUserConfigWithContext(context.Context, UserConfigRequest) (UConfig, error)
}

type UserConfigRequest struct {
	DeviceID, ClientID, AgentID string
}

type LocalConfigProvider struct{ Path string }

// ResolvedPath expands the default and ~/ paths without reading the file.
func (p LocalConfigProvider) ResolvedPath() (string, error) {
	path := p.Path
	if path == "" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if path == "" {
			path = "~/.amadeus/config.json"
		}
		path = filepath.Join(home, path[2:])
	}
	return path, nil
}

func (p LocalConfigProvider) GetUserConfigWithContext(ctx context.Context, _ UserConfigRequest) (UConfig, error) {
	if err := ctx.Err(); err != nil {
		return UConfig{}, err
	}
	path, err := p.ResolvedPath()
	if err != nil {
		return UConfig{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return UConfig{}, fmt.Errorf("read local config: %w", err)
	}
	defer f.Close()
	var file File
	limited := &io.LimitedReader{R: f, N: (1 << 20) + 1}
	d := json.NewDecoder(limited)
	d.DisallowUnknownFields()
	if err := d.Decode(&file); err != nil {
		// Do not echo arbitrary JSON tokens: this file contains credentials.
		return UConfig{}, fmt.Errorf("invalid local config JSON (%T)", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return UConfig{}, fmt.Errorf("local config must contain exactly one JSON object")
	}
	if limited.N == 0 {
		return UConfig{}, fmt.Errorf("local config exceeds 1 MiB")
	}
	u, err := file.UserConfig()
	if err != nil {
		return UConfig{}, err
	}
	if u.HistoryPath != "" && !filepath.IsAbs(u.HistoryPath) {
		u.HistoryPath = filepath.Join(filepath.Dir(path), u.HistoryPath)
	}
	return u, ctx.Err()
}

// UserConfig makes independent provider maps. A Japanese voice hint enables
// Japanese synthesis translation unless translateTo is explicitly "off".
func (f File) UserConfig() (UConfig, error) {
	key := strings.TrimSpace(f.APIKey)
	if key == "" {
		return UConfig{}, fmt.Errorf("local config requires apiKey")
	}
	rolePrompt := strings.TrimSpace(f.Role.SystemPrompt)
	if rolePrompt == "" {
		return UConfig{}, fmt.Errorf("local config requires role.systemPrompt")
	}
	q := f.Qwen
	realtimeURL := fallback(q.RealtimeURL, RealtimeURL)
	ttsURL := fallback(q.TTSInferenceURL, TTSInferenceURL)
	translateURL := fallback(q.TranslateURL, TranslateURL)
	for _, item := range []struct{ name, addr, endpoint string }{
		{"realtimeURL", realtimeURL, RealtimeURL},
		{"ttsInferenceURL", ttsURL, TTSInferenceURL},
		{"translateURL", translateURL, TranslateURL},
	} {
		if !validEndpoint(item.addr, item.endpoint) {
			return UConfig{}, fmt.Errorf("invalid qwen.%s: use the DashScope endpoint or a loopback test server", item.name)
		}
	}
	realtimeModel := fallback(q.RealtimeModel, RealtimeModel)
	ttsModel := fallback(q.TTSModel, TTSModel)
	translateModel := fallback(q.TranslateModel, TranslateModel)
	hints := slices.Clone(q.LanguageHints)
	if len(hints) == 0 {
		hints = []string{"ja"}
	}
	// The local role replies in Chinese. A Chinese voice hint alone should
	// not cause a round trip through qwen-mt for each sentence.
	hint := strings.TrimSpace(hints[0])
	translateTo := fallback(q.TranslateTo, hint)
	if strings.EqualFold(translateTo, "off") || (isChinese(hint) && isChinese(translateTo)) {
		translateTo = ""
	}
	history := 0
	if strings.TrimSpace(f.HistoryPath) != "" {
		history = 1
	}
	skin, err := NormalizeSkin(f.Skin)
	if err != nil {
		return UConfig{}, err
	}
	sysCaps := DefaultSystemCapabilities()
	if f.SystemCapabilities != nil {
		sysCaps = f.SystemCapabilities.Normalized()
	}
	return UConfig{
		SystemPrompt: rolePrompt, RoleName: f.Role.Name, UserPersona: f.Role.UserPersona,
		UserProfile: UserProfile{Nickname: strings.TrimSpace(f.Role.UserName)},
		Llm: LlmConfig{Provider: "omni", Model: realtimeModel, Config: map[string]any{
			"url": realtimeURL, "model": realtimeModel, "api_key": key, "dialect": "qwen",
			"transcription_model": q.TranscriptionModel,
		}},
		Tts: TtsConfig{Provider: "qwen_audio_tts", Config: map[string]any{
			"api_key": key, "voice": fallback(q.TTSVoice, TTSVoice), "model": ttsModel, "ws_url": ttsURL,
			"sample_rate": TTSSampleRate, "language_hints": hints, "format": "pcm",
		}},
		TranslateLLM: LlmConfig{Provider: "openai", Model: translateModel, Config: map[string]any{
			"base_url": translateURL, "api_key": key, "model": translateModel,
		}},
		Vad:        VadConfig{Provider: "server_vad"},
		Intent:     IntentConfig{Provider: "nointent"},
		MemoryMode: "none", Memory: MemoryConfig{Provider: "none"},
		TTSLanguage: translateTo, ChatHistoryConf: history, HistoryPath: strings.TrimSpace(f.HistoryPath),
		Skin: skin, SystemCapabilities: sysCaps,
	}, nil
}

// NormalizeSkin validates the optional skin setting ("default" or "christmas").
func NormalizeSkin(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default":
		return "default", nil
	case "christmas":
		return "christmas", nil
	default:
		return "", fmt.Errorf("invalid skin: use \"default\" or \"christmas\"")
	}
}

// SaveSkin updates the optional "skin" field in the local JSON config file
// while preserving existing fields and file permissions.
func (p LocalConfigProvider) SaveSkin(skin string) error {
	normalized, err := NormalizeSkin(skin)
	if err != nil {
		return err
	}
	return p.writeConfigDoc(func(doc map[string]any) {
		doc["skin"] = normalized
	})
}

// SaveSystemCapabilities updates the "systemCapabilities" block in the local
// JSON config file while preserving existing fields and file permissions.
func (p LocalConfigProvider) SaveSystemCapabilities(sc SystemCapabilities) error {
	normalized := sc.Normalized()
	return p.writeConfigDoc(func(doc map[string]any) {
		doc["systemCapabilities"] = normalized
	})
}

// CapabilitiesSidecarPath returns the standalone capabilities.json path next
// to config.json, used when no local config.json exists (e.g. fresh mobile
// installs or cloud-only mode with providers.json).
func (p LocalConfigProvider) CapabilitiesSidecarPath() (string, error) {
	cfgPath, err := p.ResolvedPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(cfgPath), "capabilities.json"), nil
}

// LoadSystemCapabilitiesSidecar reads persisted capabilities from the sidecar
// capabilities.json file when present. Returns (zero, false, nil) when the
// sidecar does not exist.
func (p LocalConfigProvider) LoadSystemCapabilitiesSidecar() (SystemCapabilities, bool, error) {
	sidecarPath, err := p.CapabilitiesSidecarPath()
	if err != nil {
		return SystemCapabilities{}, false, err
	}
	raw, err := os.ReadFile(sidecarPath)
	if err != nil {
		if os.IsNotExist(err) {
			return SystemCapabilities{}, false, nil
		}
		return SystemCapabilities{}, true, fmt.Errorf("read capabilities sidecar: %w", err)
	}
	var sc SystemCapabilities
	if err := json.Unmarshal(raw, &sc); err != nil {
		return SystemCapabilities{}, true, fmt.Errorf("invalid capabilities sidecar JSON: %w", err)
	}
	return sc.Normalized(), true, nil
}

// RemoveSystemCapabilitiesSidecar deletes any stale capabilities.json sidecar
// once config.json becomes authoritative so deleting config.json later can never
// silently resurrect obsolete sidecar settings.
func (p LocalConfigProvider) RemoveSystemCapabilitiesSidecar() error {
	sidecarPath, err := p.CapabilitiesSidecarPath()
	if err != nil {
		return err
	}
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	if err := os.Remove(sidecarPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// BackupCorruptCapabilitiesSidecar quarantines a corrupted capabilities.json by
// renaming it to capabilities.json.corrupt-<timestamp> so the broken file is
// preserved for diagnostics without silently resurrecting or bricking startups.
func (p LocalConfigProvider) BackupCorruptCapabilitiesSidecar() (string, error) {
	sidecarPath, err := p.CapabilitiesSidecarPath()
	if err != nil {
		return "", err
	}
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	if _, statErr := os.Stat(sidecarPath); statErr != nil {
		if os.IsNotExist(statErr) {
			return "", nil
		}
		return "", statErr
	}
	backupPath := fmt.Sprintf("%s.corrupt-%s", sidecarPath, time.Now().UTC().Format("20060102-150405.000"))
	if err := os.Rename(sidecarPath, backupPath); err != nil {
		return "", err
	}
	return backupPath, nil
}

// SaveSystemCapabilitiesSidecar atomically writes normalized SystemCapabilities
// to the sidecar capabilities.json file (creating the parent directory if needed).
func (p LocalConfigProvider) SaveSystemCapabilitiesSidecar(sc SystemCapabilities) error {
	sidecarPath, err := p.CapabilitiesSidecarPath()
	if err != nil {
		return err
	}
	normalized := sc.Normalized()
	encoded, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')

	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(sidecarPath), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(sidecarPath), ".amadeus-caps-*")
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
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, sidecarPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// configWriteMu serialises read-modify-write cycles on config.json across all
// providers in this process (SaveSkin and SaveSystemCapabilities can run
// concurrently from different HTTP handlers). The atomic rename alone only
// protects each write, not the read-modify-write around it.
var configWriteMu sync.Mutex

func (p LocalConfigProvider) writeConfigDoc(mutate func(doc map[string]any)) error {
	path, err := p.ResolvedPath()
	if err != nil {
		return err
	}
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("invalid local config JSON (%T)", err)
	}
	if doc == nil {
		doc = make(map[string]any)
	}
	mutate(doc)
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	mode := os.FileMode(0600)
	if info, statErr := os.Stat(path); statErr == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".amadeus-config-*")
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
	if _, err := tmp.Write(encoded); err != nil {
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

// DefaultRole returns the fallback Kurisu persona when a custom provider
// profile leaves role settings blank.
func DefaultRole() Role {
	return Role{
		Name:         "牧濑红莉栖",
		SystemPrompt: "你是牧濑红莉栖，聪明理性，偶尔会傲娇或开个玩笑。用中文简短自然地回应。",
		UserName:     "",
	}
}

// ValidateProviderURL validates a user-configured HTTP(S) or WS(S) provider
// endpoint. Public hosts require TLS (https/wss), while loopback and RFC1918 /
// local network hosts also permit plaintext (http/ws) for Ollama, LM Studio,
// or self-hosted gateways. Userinfo and fragments are always rejected.
func ValidateProviderURL(raw, expectedScheme string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("endpoint URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return fmt.Errorf("invalid endpoint URL")
	}
	if u.User != nil {
		return fmt.Errorf("endpoint URL must not include credentials")
	}
	if u.Fragment != "" {
		return fmt.Errorf("endpoint URL must not include a fragment")
	}
	scheme := strings.ToLower(u.Scheme)
	want := strings.ToLower(strings.TrimSpace(expectedScheme))
	plain := strings.TrimSuffix(want, "s")
	if scheme != want && scheme != plain {
		return fmt.Errorf("endpoint URL must use %s:// or %s://", want, plain)
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
		return fmt.Errorf("invalid endpoint host")
	}
	if scheme == plain && !isLocalOrPrivateHost(host) {
		return fmt.Errorf("public endpoint must use %s://", want)
	}
	return nil
}

func isLocalOrPrivateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// The same key is sent to all three providers. Keep the local profile from
// redirecting it to a third-party host, even over TLS.
func validEndpoint(raw, endpoint string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	scheme, _, _ := strings.Cut(endpoint, ":")
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || net.ParseIP(host).IsLoopback() {
		return u.Scheme == scheme || u.Scheme == strings.TrimSuffix(scheme, "s")
	}
	// An IPv6 zone identifier is not a DNS suffix.
	return u.Scheme == scheme && !strings.ContainsAny(host, ":%") &&
		!strings.HasPrefix(host, ".") && !strings.Contains(host, "..") &&
		(strings.HasSuffix(host, ".qianwenaiapi.com") || strings.HasSuffix(host, ".aliyuncs.com"))
}

func isChinese(lang string) bool {
	base, _, _ := strings.Cut(strings.ToLower(lang), "-")
	return base == "zh" || base == "chinese"
}

func fallback(s, def string) string {
	if s = strings.TrimSpace(s); s != "" {
		return s
	}
	return def
}
