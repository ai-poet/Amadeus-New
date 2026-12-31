package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// setTestHome 同时设 HOME（Unix）与 USERPROFILE（Windows）：os.UserHomeDir 在
// Windows 上只读后者，只设 HOME 会让 Windows 下的测试读写到真实用户目录。
func setTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestLocalConfigDefaults(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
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

func TestSystemCapabilitiesDefaultsReadAndSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	// Legacy config without systemCapabilities must remain readable and use defaults.
	if err := os.WriteFile(path, []byte(`{"apiKey":"fake-key","role":{"name":"红莉栖","systemPrompt":"你好"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	p := LocalConfigProvider{Path: path}
	cfg, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read legacy config: %v", err)
	}
	def := DefaultSystemCapabilities()
	if !reflect.DeepEqual(cfg.SystemCapabilities, def) {
		t.Fatalf("legacy config SystemCapabilities = %+v, want %+v", cfg.SystemCapabilities, def)
	}

	// Explicit systemCapabilities with partial/invalid fields gets normalized.
	if err := os.WriteFile(path, []byte(`{
		"apiKey":"fake-key",
		"role":{"name":"红莉栖","systemPrompt":"你好"},
		"systemCapabilities":{
			"screenCapture":{"enabled":false,"fps":0,"mode":"bogus"},
			"inputControl":{"enabled":false,"confirmDangerous":true,"scope":"bad"},
			"reminders":{"enabled":true,"sound":false,"missedPolicy":"invalid"},
			"mcp":{"enabled":true}
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read config with systemCapabilities: %v", err)
	}
	sc := cfg.SystemCapabilities
	if sc.ScreenCapture.Enabled || sc.ScreenCapture.FPS != def.ScreenCapture.FPS || sc.ScreenCapture.Mode != "pick" {
		t.Fatalf("screenCapture normalized unexpectedly: %+v", sc.ScreenCapture)
	}
	if sc.InputControl.Enabled || !sc.InputControl.ConfirmDangerous || sc.InputControl.Scope != "fullscreen" || sc.InputControl.Hotkey != def.InputControl.Hotkey {
		t.Fatalf("inputControl normalized unexpectedly: %+v", sc.InputControl)
	}
	if !sc.Reminders.Enabled || sc.Reminders.Sound || sc.Reminders.MissedPolicy != "fireOnce" || sc.Reminders.PersistTo != def.Reminders.PersistTo {
		t.Fatalf("reminders normalized unexpectedly: %+v", sc.Reminders)
	}
	if !sc.MCP.Enabled || sc.MCP.ServerName != "amadeus-nsgo" || sc.MCP.ProtocolVersion != "2025-06-18" {
		t.Fatalf("mcp normalized unexpectedly: %+v", sc.MCP)
	}

	// SaveSystemCapabilities persists cleanly while preserving other fields and file permissions.
	updated := def
	updated.Reminders.Enabled = false
	updated.Reminders.Sound = false
	updated.Reminders.MissedPolicy = "skip"
	updated.ScreenCapture.FPS = 5
	updated.ScreenCapture.Mode = "stream"
	updated.MCP.Enabled = false
	if err := p.SaveSystemCapabilities(updated); err != nil {
		t.Fatalf("SaveSystemCapabilities: %v", err)
	}
	cfg, err = p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read after SaveSystemCapabilities: %v", err)
	}
	if !reflect.DeepEqual(cfg.SystemCapabilities, updated) {
		t.Fatalf("after SaveSystemCapabilities = %+v, want %+v", cfg.SystemCapabilities, updated)
	}
	if cfg.RoleName != "红莉栖" || cfg.Llm.Config["api_key"] != "fake-key" {
		t.Fatalf("other fields altered after SaveSystemCapabilities: role=%q", cfg.RoleName)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows 不实现 POSIX 权限位（Go 在 Windows 上 Perm() 恒为 0666/0777 之类），跳过。
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatalf("config permissions leaked: %o", info.Mode().Perm())
	}

	// Unknown top-level field must still be rejected.
	if err := os.WriteFile(path, []byte(`{"apiKey":"fake-key","role":{"systemPrompt":"你好"},"unknownTop":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{}); err == nil {
		t.Fatal("expected error for unknown top-level field")
	}
}

// TestSystemCapabilitiesPartialBlockKeepsBoolDefaults covers S3: a section that
// is present but omits booleans must keep the default values instead of
// silently turning them false.
func TestSystemCapabilitiesPartialBlockKeepsBoolDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{
		"apiKey":"fake-key",
		"role":{"name":"红莉栖","systemPrompt":"你好"},
		"systemCapabilities":{"reminders":{"sound":false}}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	p := LocalConfigProvider{Path: path}
	cfg, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read partial systemCapabilities: %v", err)
	}
	sc := cfg.SystemCapabilities
	if !sc.Reminders.Enabled {
		t.Fatalf("reminders.enabled must default to true when omitted: %+v", sc.Reminders)
	}
	if sc.Reminders.Sound {
		t.Fatalf("explicit reminders.sound=false must win: %+v", sc.Reminders)
	}
	if !sc.MCP.Enabled || !sc.ScreenCapture.Enabled || !sc.InputControl.ConfirmDangerous || sc.InputControl.Enabled {
		t.Fatalf("omitted booleans must keep defaults (screenCapture available, inputControl unsupported): %+v", sc)
	}
	if sc.ScreenCapture.FPS != 2 || sc.MCP.ServerName != "amadeus-nsgo" {
		t.Fatalf("omitted non-boolean fields must keep defaults: %+v", sc)
	}

	// A section given as an empty object also keeps all defaults.
	if err := os.WriteFile(path, []byte(`{
		"apiKey":"fake-key",
		"role":{"systemPrompt":"你好"},
		"systemCapabilities":{"mcp":{}}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.SystemCapabilities.MCP.Enabled || !cfg.SystemCapabilities.Reminders.Enabled || !cfg.SystemCapabilities.Reminders.Sound {
		t.Fatalf("empty section must keep defaults: %+v", cfg.SystemCapabilities)
	}
}

// TestConcurrentSaveSkinAndCapabilities covers S2: concurrent writers must not
// lose each other's updates.
func TestConcurrentSaveSkinAndCapabilities(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"apiKey":"fake-key","role":{"name":"红莉栖","systemPrompt":"你好"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	p := LocalConfigProvider{Path: path}
	updated := DefaultSystemCapabilities()
	updated.Reminders.Sound = false

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			skin := "default"
			if i%2 == 0 {
				skin = "christmas"
			}
			if err := p.SaveSkin(skin); err != nil {
				t.Errorf("SaveSkin: %v", err)
			}
		}(i)
		go func() {
			defer wg.Done()
			if err := p.SaveSystemCapabilities(updated); err != nil {
				t.Errorf("SaveSystemCapabilities: %v", err)
			}
		}()
	}
	wg.Wait()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config vanished: %v", err)
	}
	cfg, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read after concurrent saves: %v", err)
	}
	if cfg.SystemCapabilities.Reminders.Sound {
		t.Fatalf("systemCapabilities update lost in concurrent save: %+v", cfg.SystemCapabilities)
	}
	if cfg.RoleName != "红莉栖" || cfg.Llm.Config["api_key"] != "fake-key" {
		t.Fatalf("other fields lost in concurrent save: role=%q", cfg.RoleName)
	}
}

// TestSystemCapabilitiesNestedUnknownFieldRejected covers R-S4: the custom
// UnmarshalJSON keeps the outer decoder's DisallowUnknownFields contract for
// nested keys (a typo must not silently fall back to the default).
func TestSystemCapabilitiesNestedUnknownFieldRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{
		"apiKey":"fake-key",
		"role":{"systemPrompt":"你好"},
		"systemCapabilities":{"mcp":{"enabld":false}}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	p := LocalConfigProvider{Path: path}
	if _, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{}); err == nil {
		t.Fatal("unknown nested systemCapabilities field must be rejected")
	}
	// The same holds for a typo inside another nested block.
	if err := os.WriteFile(path, []byte(`{
		"apiKey":"fake-key",
		"role":{"systemPrompt":"你好"},
		"systemCapabilities":{"reminders":{"sund":false}}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{}); err == nil {
		t.Fatal("unknown nested reminders field must be rejected")
	}
	// Valid nested keys still decode (and still overlay defaults).
	if err := os.WriteFile(path, []byte(`{
		"apiKey":"fake-key",
		"role":{"systemPrompt":"你好"},
		"systemCapabilities":{"mcp":{"enabled":false,"serverName":"x"}}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("valid nested block: %v", err)
	}
	if cfg.SystemCapabilities.MCP.Enabled || cfg.SystemCapabilities.MCP.ServerName != "x" || !cfg.SystemCapabilities.Reminders.Enabled {
		t.Fatalf("unexpected decode: %+v", cfg.SystemCapabilities)
	}
}

func TestFunCapabilitiesDefaultsNormalizationAndUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	p := LocalConfigProvider{Path: path}

	// Legacy config without "fun" receives all Fun defaults.
	if err := os.WriteFile(path, []byte(`{"apiKey":"fake-key","role":{"systemPrompt":"你好"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read legacy config: %v", err)
	}
	fun := cfg.SystemCapabilities.Fun
	if !fun.PetBubbles.Enabled || fun.PetBubbles.QuietHours != "00:00-07:00" ||
		fun.PetBubbles.MaxPerDay != 6 || fun.PetBubbles.IntervalMinMinutes != 120 ||
		fun.PetBubbles.IntervalMaxMinutes != 240 || !fun.NotifyVoice.Enabled {
		t.Fatalf("unexpected Fun defaults: %+v", fun)
	}
	// Phase 2 (2026-12-28): petGestures on, callMe off (10:00-21:00, 1/day, 6h), screenAware off.
	if !fun.PetGestures.Enabled || fun.CallMe.Enabled || fun.CallMe.WakingHours != "10:00-21:00" ||
		fun.CallMe.MaxPerDay != 1 || fun.CallMe.MinGapHours != 6 || fun.ScreenAware.Enabled {
		t.Fatalf("unexpected phase-2 Fun defaults: %+v", fun)
	}

	// Partial fun block preserves omitted boolean defaults and normalizes invalid ranges.
	if err := os.WriteFile(path, []byte(`{
		"apiKey":"fake-key",
		"role":{"systemPrompt":"你好"},
		"systemCapabilities":{
			"fun":{
				"petBubbles":{"quietHours":"bad","maxPerDay":0,"intervalMinMinutes":180,"intervalMaxMinutes":60}
			}
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read partial fun config: %v", err)
	}
	fun = cfg.SystemCapabilities.Fun
	if !fun.PetBubbles.Enabled || !fun.NotifyVoice.Enabled {
		t.Fatalf("omitted fun booleans must stay true: %+v", fun)
	}
	if fun.PetBubbles.QuietHours != "00:00-07:00" || fun.PetBubbles.MaxPerDay != 6 ||
		fun.PetBubbles.IntervalMinMinutes != 180 || fun.PetBubbles.IntervalMaxMinutes != 180 {
		t.Fatalf("fun normalization failed: %+v", fun)
	}

	// Explicit false booleans and custom quietHours persist through SaveSystemCapabilities.
	updated := DefaultSystemCapabilities()
	updated.Fun.PetBubbles.Enabled = false
	updated.Fun.PetBubbles.QuietHours = "23:00-07:00"
	updated.Fun.PetBubbles.MaxPerDay = 4
	updated.Fun.NotifyVoice.Enabled = false
	if err := p.SaveSystemCapabilities(updated); err != nil {
		t.Fatalf("SaveSystemCapabilities: %v", err)
	}
	cfg, err = p.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("read after save: %v", err)
	}
	if !reflect.DeepEqual(cfg.SystemCapabilities.Fun, updated.Fun) {
		t.Fatalf("saved Fun = %+v, want %+v", cfg.SystemCapabilities.Fun, updated.Fun)
	}

	// Unknown fields inside fun (including disallowed user-editable "bubbles") are rejected.
	for name, raw := range map[string]string{
		"unknown fun key":  `{"apiKey":"fake-key","role":{"systemPrompt":"你好"},"systemCapabilities":{"fun":{"bogus":true}}}`,
		"petBubbles typo":  `{"apiKey":"fake-key","role":{"systemPrompt":"你好"},"systemCapabilities":{"fun":{"petBubbles":{"enabld":false}}}}`,
		"custom bubbles":   `{"apiKey":"fake-key","role":{"systemPrompt":"你好"},"systemCapabilities":{"fun":{"petBubbles":{"bubbles":{"day":["x"]}}}}}`,
		"notifyVoice typo": `{"apiKey":"fake-key","role":{"systemPrompt":"你好"},"systemCapabilities":{"fun":{"notifyVoice":{"enabld":false}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := p.GetUserConfigWithContext(t.Context(), UserConfigRequest{}); err == nil {
				t.Fatalf("%s must be rejected by DisallowUnknownFields", name)
			}
		})
	}
}
