package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateProviderURL(t *testing.T) {
	valid := []struct {
		raw    string
		scheme string
	}{
		{"https://api.deepseek.com/v1", "https"},
		{"http://127.0.0.1:11434/v1", "https"},
		{"http://localhost:1234/v1", "https"},
		{"http://192.168.1.20:11434/v1", "https"},
		{"http://10.0.0.5:8000/v1", "https"},
		{"http://mac-studio.local:11434/v1", "https"},
		{"wss://api.openai.com/v1/realtime", "wss"},
		{"ws://127.0.0.1:9000/v1", "wss"},
		{"ws://192.168.0.12:8080/xiaozhi/v1", "wss"},
	}
	for _, tc := range valid {
		if err := ValidateProviderURL(tc.raw, tc.scheme); err != nil {
			t.Errorf("ValidateProviderURL(%q, %q) unexpected error: %v", tc.raw, tc.scheme, err)
		}
	}

	invalid := []struct {
		raw    string
		scheme string
	}{
		{"", "https"},
		{"http://api.deepseek.com/v1", "https"},
		{"ws://api.openai.com/v1/realtime", "wss"},
		{"https://user:pass@api.deepseek.com/v1", "https"},
		{"https://api.deepseek.com/v1#frag", "https"},
		{"ftp://127.0.0.1/v1", "https"},
		{"https://api.openai.com/v1/realtime", "wss"},
	}
	for _, tc := range invalid {
		if err := ValidateProviderURL(tc.raw, tc.scheme); err == nil {
			t.Errorf("ValidateProviderURL(%q, %q) expected error, got nil", tc.raw, tc.scheme)
		}
	}
}

func TestMaskAPIKey(t *testing.T) {
	if got := MaskAPIKey(""); got != "" {
		t.Fatalf("empty mask = %q", got)
	}
	if got := MaskAPIKey("abcd"); got != "****" {
		t.Fatalf("short mask = %q", got)
	}
	if got := MaskAPIKey("sk-1234567890abcdef"); got != "sk-12****cdef" {
		t.Fatalf("sk mask = %q, want sk-12****cdef", got)
	}
}

func TestProviderManagerCRUDLegacyAndSecretIsolation(t *testing.T) {
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(legacyPath, []byte(`{
		"apiKey": "sk-legacy-secret-9999",
		"role": {"name": "牧濑红莉栖", "systemPrompt": "测试人设"}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	secrets := NewMemorySecretStore()
	provPath := filepath.Join(dir, "providers.json")
	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: legacyPath,
		Secrets:          secrets,
		InitialMode:      "auto",
	})
	if err != nil {
		t.Fatalf("NewProviderManager: %v", err)
	}

	// Legacy config.json auto-activates in auto mode on first run.
	if got := mgr.ActiveID(); got != LegacyLocalProfileID {
		t.Fatalf("initial activeID = %q, want %q", got, LegacyLocalProfileID)
	}

	// Upsert a DeepSeek Chat Completions profile with API key stored only in SecretStore.
	dsView, err := mgr.Upsert(ProviderProfile{
		Name:        "DeepSeek",
		Kind:        ProviderChatOpenAI,
		EndpointURL: "https://api.deepseek.com/v1",
		Model:       "deepseek-chat",
		APIKey:      "sk-ds-secret-1234",
		TTSMode:     TTSModeOpenAI,
		TTSModel:    "tts-1",
		TTSVoice:    "alloy",
	}, UpsertOptions{})
	if err != nil {
		t.Fatalf("Upsert DeepSeek: %v", err)
	}
	if !dsView.HasAPIKey || dsView.APIKeyMasked != "sk-ds****1234" {
		t.Fatalf("unexpected mask/hasKey: %+v", dsView)
	}
	if dsView.SupportsVoiceInput {
		t.Fatalf("chat_openai without STT must not claim voice input support")
	}
	if !dsView.SupportsTTS {
		t.Fatalf("chat_openai with openai_tts must report SupportsTTS")
	}

	// Verify providers.json on disk never contains the plaintext API key!
	rawDisk, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatalf("read providers.json: %v", err)
	}
	if strings.Contains(string(rawDisk), "sk-ds-secret-1234") {
		t.Fatalf("providers.json leaked plaintext API key: %s", string(rawDisk))
	}

	// Activate DeepSeek and verify UConfig conversion fills default role.
	if _, err := mgr.Activate(dsView.ID); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	uCfg, err := mgr.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatalf("GetUserConfigWithContext: %v", err)
	}
	if uCfg.Llm.Provider != "openai_chat" || uCfg.Llm.Model != "deepseek-chat" || uCfg.Llm.Config["api_key"] != "sk-ds-secret-1234" {
		t.Fatalf("unexpected chat UConfig LLM: %+v", uCfg.Llm)
	}
	if uCfg.Tts.Provider != "openai_tts" || uCfg.Tts.Config["voice"] != "alloy" {
		t.Fatalf("unexpected chat UConfig TTS: %+v", uCfg.Tts)
	}
	if uCfg.SystemPrompt == "" {
		t.Fatal("default Kurisu SystemPrompt should be populated")
	}

	// Reload from disk and verify active profile & secret resolution survive restart.
	mgr2, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: legacyPath,
		Secrets:          secrets,
	})
	if err != nil {
		t.Fatalf("reload ProviderManager: %v", err)
	}
	if mgr2.ActiveID() != dsView.ID {
		t.Fatalf("reloaded activeID = %q, want %q", mgr2.ActiveID(), dsView.ID)
	}

	// Deleting active custom profile falls back to builtin cloud_official and deletes secret.
	activeChanged, err := mgr2.Delete(dsView.ID)
	if err != nil || !activeChanged {
		t.Fatalf("Delete active: changed=%v err=%v", activeChanged, err)
	}
	if mgr2.ActiveID() != BuiltinCloudOfficialID {
		t.Fatalf("after delete activeID = %q, want %q", mgr2.ActiveID(), BuiltinCloudOfficialID)
	}
	if _, ok, _ := secrets.Get("provider:" + dsView.ID + ":apiKey"); ok {
		t.Fatal("deleted profile secret should have been removed from SecretStore")
	}

	// Built-in cloud_official cannot be deleted.
	if _, err := mgr2.Delete(BuiltinCloudOfficialID); err == nil {
		t.Fatal("expected error deleting builtin cloud_official")
	}
}

func TestLocalOllamaAllowsEmptyAPIKey(t *testing.T) {
	p := ProviderProfile{
		Name:        "Local Ollama",
		Kind:        ProviderChatOpenAI,
		EndpointURL: "http://127.0.0.1:11434/v1",
		Model:       "qwen2.5:7b",
		TTSMode:     TTSModeOff,
	}
	u, err := p.ToUserConfig()
	if err != nil {
		t.Fatalf("local Ollama should not require apiKey: %v", err)
	}
	if u.Llm.Provider != "openai_chat" || u.Tts.Provider != "off" {
		t.Fatalf("unexpected Ollama UConfig: llm=%+v tts=%+v", u.Llm, u.Tts)
	}
}

func TestPresetsAndRejectCustomCloud(t *testing.T) {
	presets := ProviderPresets()
	if len(presets) != 3 {
		t.Fatalf("len(ProviderPresets()) = %d, want 3 local protocols", len(presets))
	}
	wantKinds := []ProviderKind{ProviderRealtimeQwen, ProviderRealtimeOpenAI, ProviderChatOpenAI}
	for i, want := range wantKinds {
		if presets[i].Kind != want {
			t.Fatalf("presets[%d].Kind = %q, want %q", i, presets[i].Kind, want)
		}
	}

	dir := t.TempDir()
	provPath := filepath.Join(dir, "providers.json")
	// Simulate an obsolete providers.json containing a removed cloud_custom profile.
	if err := os.WriteFile(provPath, []byte(`{
		"version": 1,
		"activeId": "p-old-cloud",
		"profiles": [
			{"id":"p-old-cloud","name":"旧自建云端","kind":"cloud_custom","managerURL":"https://example.com/xiaozhi","wsURL":"wss://example.com/xiaozhi/v1"}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatalf("NewProviderManager: %v", err)
	}
	if got := mgr.ActiveID(); got != BuiltinCloudOfficialID {
		t.Fatalf("obsolete cloud_custom activeId should fall back to %q, got %q", BuiltinCloudOfficialID, got)
	}
	_, views := mgr.ListViews()
	if len(views) != 1 || views[0].ID != BuiltinCloudOfficialID {
		t.Fatalf("expected only builtin cloud_official view, got %+v", views)
	}

	// Upsert must reject both cloud_official and obsolete cloud_custom.
	if _, err := mgr.Upsert(ProviderProfile{Name: "云端副本", Kind: ProviderCloudOfficial}, UpsertOptions{}); err == nil {
		t.Fatal("expected error upserting cloud_official")
	}
	if _, err := mgr.Upsert(ProviderProfile{Name: "自建云端", Kind: ProviderKind("cloud_custom")}, UpsertOptions{}); err == nil {
		t.Fatal("expected error upserting obsolete cloud_custom")
	}
}
