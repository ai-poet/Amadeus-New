package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLocalConfigDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".amadeus")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{
        "apiKey":"  fake-key  ",
        "role":{"name":"角色","systemPrompt":"  你好  ","userName":"小林"}
    }`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", "~/.amadeus/config.json", path} {
		cfg, err := (LocalConfigProvider{Path: p}).GetUserConfigWithContext(t.Context(), UserConfigRequest{DeviceID: "cli", AgentID: "local"})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Llm.Provider != "omni" || cfg.Llm.Model != "qwen3.8-omni-flash-realtime" ||
			cfg.Llm.Config["dialect"] != "qwen" || cfg.Llm.Config["url"] != RealtimeURL || cfg.Llm.Config["model"] != cfg.Llm.Model {
			t.Fatalf("LLM: %+v", cfg.Llm)
		}
		tts := cfg.Tts.Config
		if cfg.Tts.Provider != "qwen_audio_tts" || tts["model"] != "cosyvoice-v3-flash" || tts["ws_url"] != TTSInferenceURL ||
			tts["sample_rate"] != 24000 || tts["format"] != "pcm" || tts["voice"] != TTSVoice || !slices.Equal(tts["language_hints"].([]string), []string{"ja"}) {
			t.Fatalf("TTS: %+v", cfg.Tts)
		}
		if cfg.TranslateLLM.Provider != "openai" || cfg.TranslateLLM.Model != "qwen-mt-flash" || cfg.TranslateLLM.Config["base_url"] != TranslateURL || cfg.TTSLanguage != "ja" {
			t.Fatalf("translation: %+v", cfg.TranslateLLM)
		}
		for _, provider := range []map[string]any{cfg.Llm.Config, tts, cfg.TranslateLLM.Config} {
			if provider["api_key"] != "fake-key" {
				t.Fatal("missing or untrimmed API key")
			}
		}
		if cfg.RoleName != "角色" || cfg.SystemPrompt != "你好" || cfg.UserProfile.Nickname != "小林" ||
			cfg.MemoryMode != "none" || cfg.ChatHistoryConf != 0 || cfg.Vad.Provider != "server_vad" || cfg.BackgroundTaskLLM.Provider != "" || len(cfg.Intent.Functions) > 0 {
			t.Fatal("unexpected role or local defaults")
		}
	}
}

func TestLocalConfigOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(path, []byte(`{
        "apiKey":"fake",
        "role":{"systemPrompt":"role","userPersona":"override"},
        "qwen":{"realtimeURL":"ws://127.0.0.1:1234/realtime","realtimeModel":"test-model",
            "ttsInferenceURL":"ws://localhost:8080/test","ttsVoice":"voice","languageHints":["zh","en"],
            "translateURL":"http://[::1]:1234/translate","translateModel":"test-mt","translateTo":"off"},
        "historyPath":"messages.json"
    }`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := (LocalConfigProvider{Path: path}).GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HistoryPath != filepath.Join(dir, "messages.json") || cfg.ChatHistoryConf != 1 || cfg.UserPersona != "override" ||
		cfg.Llm.Model != "test-model" || cfg.Llm.Config["url"] != "ws://127.0.0.1:1234/realtime" ||
		cfg.Tts.Config["ws_url"] != "ws://localhost:8080/test" || cfg.Tts.Config["voice"] != "voice" ||
		!slices.Equal(cfg.Tts.Config["language_hints"].([]string), []string{"zh", "en"}) ||
		cfg.TranslateLLM.Config["base_url"] != "http://[::1]:1234/translate" || cfg.TranslateLLM.Model != "test-mt" || cfg.TTSLanguage != "" {
		t.Fatal("lost local override")
	}
}

func TestLocalConfigRejectsInvalidInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	provider := LocalConfigProvider{Path: path}
	const valid = `{"apiKey":"fake-secret","role":{"systemPrompt":"role"}}`
	for name, data := range map[string]string{
		"missing key":        `{"role":{"systemPrompt":"role"}}`,
		"missing prompt":     `{"apiKey":"fake-secret"}`,
		"malformed":          `{"apiKey":"fake-secret"`,
		"unknown field":      `{"fake-secret":"key"}`,
		"trailing JSON":      valid + " {}",
		"oversize":           valid + strings.Repeat(" ", 1<<20),
		"insecure URL":       `{"apiKey":"fake-secret","role":{"systemPrompt":"role"},"qwen":{"ttsInferenceURL":"ws://example.org/tts"}}`,
		"untrusted TLS host": `{"apiKey":"fake-secret","role":{"systemPrompt":"role"},"qwen":{"ttsInferenceURL":"wss://example.org/tts"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := provider.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
			if err == nil || strings.Contains(err.Error(), "fake-secret") {
				t.Fatal("missing or unsafe config error")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := provider.GetUserConfigWithContext(ctx, UserConfigRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestExampleConfig(t *testing.T) {
	provider := LocalConfigProvider{Path: filepath.Join("..", "..", "config.example.json")}
	cfg, err := provider.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if TTSVoice != "longanyang" || cfg.Tts.Config["voice"] != TTSVoice {
		t.Fatal("the default and example must use the public longanyang voice")
	}
	// cosyvoice-v3.5-flash only accepts cloned/designed voices and rejects
	// longanyang with "Invalid voice, SetVoice failed", so the default and
	// the example must name a model from whose voice list longanyang comes.
	if TTSModel != "cosyvoice-v3-flash" || cfg.Tts.Config["model"] != TTSModel {
		t.Fatalf("the default and example must use a model that accepts the longanyang system voice, got %v", cfg.Tts.Config["model"])
	}
}

func TestValidEndpoint(t *testing.T) {
	for _, tc := range []struct {
		url, endpoint string
		want          bool
	}{
		{"wss://dashscope.aliyuncs.com/api-ws/v1/realtime", RealtimeURL, true},
		{"https://dashscope-intl.aliyuncs.com/compatible-mode/v1/chat/completions", TranslateURL, true},
		{"wss://ap-southeast-1.maas.qianwenaiapi.com/api-ws/v1/inference", TTSInferenceURL, true},
		{"wss://ws-demo.cn-beijing.maas.aliyuncs.com/api-ws/v1/realtime", RealtimeURL, true},
		{"https://ws-demo.maas.QianwenAIAPI.com:443/v1", TranslateURL, true},
		{"http://127.0.0.2:8080/translate", TranslateURL, true},
		{"ws://[::1]:8080", TTSInferenceURL, true},
		{"https://example.org/translate", TranslateURL, false},
		{"https://notaliyuncs.com", TranslateURL, false},
		{"https://[fe80::1%25foo.aliyuncs.com]", TranslateURL, false},
		{"wss://maas.qianwenaiapi.com.example.org", RealtimeURL, false},
		{"wss://user@dashscope.aliyuncs.com", RealtimeURL, false},
		{"https://dashscope.aliyuncs.com/#fragment", TranslateURL, false},
		{"http://dashscope.aliyuncs.com", TranslateURL, false},
		{"ws://maas.qianwenaiapi.com", TTSInferenceURL, false},
		{"https://dashscope.aliyuncs.com", RealtimeURL, false},
		{"wss://dashscope.aliyuncs.com", TranslateURL, false},
	} {
		if got := validEndpoint(tc.url, tc.endpoint); got != tc.want {
			t.Errorf("validEndpoint(%q, %q) = %t, want %t", tc.url, tc.endpoint, got, tc.want)
		}
	}
}

func TestTranslationForChineseVoice(t *testing.T) {
	for _, tc := range []struct{ hint, target, want string }{
		{"zh", "", ""},
		{"zh-CN", "", ""},
		{"zh", "zh", ""},
		{"zh", "Chinese", ""},
		{"zh", "en", "en"},
		{"ja", "off", ""},
		{"ja", "", "ja"},
		{"ja", "Japanese", "Japanese"},
	} {
		file := File{
			APIKey: "fake", Role: Role{SystemPrompt: "用中文回答"},
			Qwen: Qwen{LanguageHints: []string{tc.hint}, TranslateTo: tc.target},
		}
		cfg, err := file.UserConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.TTSLanguage != tc.want {
			t.Errorf("hint=%q translateTo=%q: TTSLanguage=%q, want %q", tc.hint, tc.target, cfg.TTSLanguage, tc.want)
		}
	}
}

func TestLocalConfigSkinAndSaveSkin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"apiKey":"fake-key","role":{"name":"红莉栖","systemPrompt":"你好"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	p := LocalConfigProvider{Path: path}
	cfg, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skin != "default" {
		t.Fatalf("default skin = %q, want default", cfg.Skin)
	}

	if err := p.SaveSkin("christmas"); err != nil {
		t.Fatalf("SaveSkin: %v", err)
	}
	cfg, err = p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skin != "christmas" || cfg.RoleName != "红莉栖" || cfg.Llm.Config["api_key"] != "fake-key" {
		t.Fatalf("after SaveSkin: skin=%q role=%q", cfg.Skin, cfg.RoleName)
	}

	if err := p.SaveSkin("invalid"); err == nil {
		t.Fatal("expected error for invalid skin")
	}
}
