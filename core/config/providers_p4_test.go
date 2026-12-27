package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R-01: a qwen profile must never be handed the clone-only CosyVoice v3.5
// model together with the public longanyang system voice — the TTS socket
// rejects that pair with "Invalid voice, SetVoice failed".
func TestQwenTTSPairsPublicVoiceWithV3Model(t *testing.T) {
	cases := []struct {
		name     string
		ttsModel string
		ttsVoice string
		want     string
	}{
		{"placeholder model", "", "", TTSModel},
		{"legacy v3.5 with default voice", "cosyvoice-v3.5-flash", "", TTSModel},
		{"legacy v3.5 with longanyang", "cosyvoice-v3.5-flash", "longanyang", TTSModel},
		{"legacy v3.5 with another public voice", "cosyvoice-v3.5-flash", "longwan", TTSModel},
		{"legacy v3.5 with cloned voice stays", "cosyvoice-v3.5-flash", "cosyvoice-v3.5-flash-myclone-20260101", "cosyvoice-v3.5-flash"},
		{"explicit v3 stays", "cosyvoice-v3-flash", "longanyang", "cosyvoice-v3-flash"},
		{"explicit v3 plus stays", "cosyvoice-v2", "longanyang", "cosyvoice-v2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ApplyProviderDefaults(ProviderProfile{
				Kind:     ProviderRealtimeQwen,
				APIKey:   "sk-ws-real-key-0000",
				TTSModel: tc.ttsModel,
				TTSVoice: tc.ttsVoice,
			})
			if p.TTSModel != tc.want {
				t.Fatalf("defaults ttsModel = %q, want %q", p.TTSModel, tc.want)
			}
			u, err := p.ToUserConfig()
			if err != nil {
				t.Fatalf("ToUserConfig: %v", err)
			}
			if got := u.Tts.Config["model"]; got != tc.want {
				t.Fatalf("session tts model = %v, want %q", got, tc.want)
			}
		})
	}
}

// R-01: the qwen TTS config of a fresh profile must be complete (voice,
// ws_url, sample rate, hints) like the legacy config.json path.
func TestQwenProfileToUserConfigCompleteTTS(t *testing.T) {
	p := ApplyProviderDefaults(ProviderProfile{Kind: ProviderRealtimeQwen, APIKey: "sk-ws-real-key-0000"})
	u, err := p.ToUserConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg := u.Tts.Config
	if u.Tts.Provider != "qwen_audio_tts" || cfg["voice"] != TTSVoice || cfg["ws_url"] != TTSInferenceURL ||
		cfg["model"] != TTSModel || cfg["sample_rate"] != TTSSampleRate || cfg["format"] != "pcm" {
		t.Fatalf("unexpected qwen TTS config: %+v", u.Tts)
	}
	if u.Llm.Provider != "omni" || u.Llm.Model != RealtimeModel || u.Llm.Config["dialect"] != "qwen" {
		t.Fatalf("unexpected omni LLM config: %+v", u.Llm)
	}
	// The legacy config.json path (translates Japanese) must not leak into a
	// fresh profile's English/Chinese hints.
	if got := cfg["language_hints"].([]string); len(got) != 1 || got[0] != "zh" {
		t.Fatalf("language hints = %v, want [zh]", got)
	}
	if u.TTSLanguage != "" {
		t.Fatalf("TTSLanguage = %q, want empty (no translation round trip)", u.TTSLanguage)
	}
}

// R-03: example keys are refused before anything touches the secret store.
func TestPlaceholderAPIKeyRejected(t *testing.T) {
	dir := t.TempDir()
	secrets := NewMemorySecretStore()
	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    filepath.Join(dir, "providers.json"),
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sk-ws-INVALID-TEST-KEY", "your-api-key", "sk-xxx-1234", "changeme-please"} {
		_, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, APIKey: key}, UpsertOptions{})
		if !errors.Is(err, ErrPlaceholderAPIKey) {
			t.Fatalf("Upsert(%q) error = %v, want ErrPlaceholderAPIKey", key, err)
		}
	}
	if _, ok, _ := secrets.Get("provider:p-missing:apiKey"); ok {
		t.Fatal("placeholder key must not reach the secret store")
	}
	// A real-looking key that merely contains "test" is still accepted.
	view, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, APIKey: "sk-qwen-test-key-1234"}, UpsertOptions{})
	if err != nil {
		t.Fatalf("Upsert real-looking key: %v", err)
	}
	if view.APIKeyMasked != "sk-qw****1234" {
		t.Fatalf("masked = %q", view.APIKeyMasked)
	}
}

// R-03: a providers.json left by an older build with a placeholder profile in
// it must not surface that profile after restart.
func TestPlaceholderProfileDroppedOnLoad(t *testing.T) {
	dir := t.TempDir()
	provPath := filepath.Join(dir, "providers.json")
	raw := `{"version":1,"activeId":"p-bad","profiles":[
		{"id":"p-bad","name":"千问（Qwen）","kind":"realtime_qwen","endpointURL":"` + RealtimeURL + `","model":"` + RealtimeModel + `","apiKey":"sk-ws-INVALID-TEST-KEY"},
		{"id":"p-good","name":"Qwen Real Key 2","kind":"realtime_qwen","endpointURL":"` + RealtimeURL + `","model":"` + RealtimeModel + `","secretRef":"provider:p-good:apiKey"}
	]}`
	if err := os.WriteFile(provPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatal(err)
	}
	active, views := mgr.ListViews()
	for _, v := range views {
		if v.ID == "p-bad" {
			t.Fatal("placeholder profile must be dropped on load")
		}
	}
	if active != BuiltinCloudOfficialID {
		t.Fatalf("activeId = %q, want %q (fallback when the dropped placeholder was active)", active, BuiltinCloudOfficialID)
	}
}

// R-02/R-03: saving a draft without an ID updates a same-name profile instead
// of creating duplicates; an explicit unknown ID still creates a copy.
func TestUpsertWithoutIDUpdatesSameNameProfile(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    filepath.Join(dir, "providers.json"),
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, Name: "Qwen Real Key 2", APIKey: "sk-ws-real-key-0001"}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, Name: "Qwen Real Key 2", APIKey: "sk-ws-real-key-0001"}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Fatalf("keyless re-save created %q, want update of %q", again.ID, first.ID)
	}
	copied, err := mgr.Upsert(ProviderProfile{ID: "p-new-copy-0001", Kind: ProviderRealtimeQwen, Name: "Qwen Real Key 2", APIKey: "sk-ws-real-key-0001"}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if copied.ID == first.ID {
		t.Fatal("explicit new ID must create a separate profile (copy)")
	}
	_, views := mgr.ListViews()
	n := 0
	for _, v := range views {
		if strings.HasPrefix(v.ID, "p-") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("custom profiles = %d, want 2", n)
	}
}
