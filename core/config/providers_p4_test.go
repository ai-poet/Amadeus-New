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

// R-01 (2026-12-27 retest): the realtime session voice must not reuse the
// CosyVoice TTS voice. ttsVoice=longanyang stays on the external TTS config,
// while the omni/realtime llmCfg carries no "voice" unless a dedicated
// SessionVoice is set.
func TestRealtimeProfileDoesNotLeakTTSVoiceIntoSession(t *testing.T) {
	for _, mode := range []TTSMode{TTSModeQwen, TTSModeOpenAI, TTSModeNative, TTSModeOff} {
		p := ApplyProviderDefaults(ProviderProfile{
			Kind:     ProviderRealtimeQwen,
			APIKey:   "sk-ws-real-key-0000",
			TTSMode:  mode,
			TTSVoice: "longanyang",
		})
		u, err := p.ToUserConfig()
		if err != nil {
			t.Fatalf("mode %s: ToUserConfig: %v", mode, err)
		}
		if v, ok := u.Llm.Config["voice"]; ok {
			t.Fatalf("mode %s: llmCfg[voice] = %v, want absent (TTSVoice is an external TTS voice)", mode, v)
		}
		if mode == TTSModeQwen {
			if u.Tts.Provider != "qwen_audio_tts" || u.Tts.Config["voice"] != "longanyang" {
				t.Fatalf("external CosyVoice TTS must still use longanyang: %+v", u.Tts)
			}
		}
		if mode == TTSModeOpenAI {
			if u.Tts.Provider != "openai_tts" || u.Tts.Config["voice"] != "longanyang" {
				t.Fatalf("external OpenAI TTS must still use the configured voice: %+v", u.Tts)
			}
		}
	}
	// OpenAI realtime kind follows the same rule.
	p := ApplyProviderDefaults(ProviderProfile{
		Kind:     ProviderRealtimeOpenAI,
		APIKey:   "sk-real-openai-key-0000",
		TTSVoice: "alloy",
	})
	u, err := p.ToUserConfig()
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := u.Llm.Config["voice"]; ok {
		t.Fatalf("openai realtime llmCfg[voice] = %v, want absent", v)
	}
	// An explicit SessionVoice is the only thing that reaches the session.
	p.SessionVoice = "marin"
	u, err = p.ToUserConfig()
	if err != nil {
		t.Fatal(err)
	}
	if u.Llm.Config["voice"] != "marin" {
		t.Fatalf("llmCfg[voice] = %v, want marin", u.Llm.Config["voice"])
	}
}

// R-03 residual: an older build stored the placeholder key only in the
// secret store (providers.json has secretRef, apiKey empty). Loading and
// activating must resolve the reference before deciding.
func TestSecretRefPlaceholderProfileDroppedOnLoadAndActivate(t *testing.T) {
	dir := t.TempDir()
	provPath := filepath.Join(dir, "providers.json")
	raw := `{"version":1,"activeId":"p-good","profiles":[
		{"id":"p-fake","name":"千问（Qwen）","kind":"realtime_qwen","endpointURL":"` + RealtimeURL + `","model":"` + RealtimeModel + `","secretRef":"provider:p-fake:apiKey"},
		{"id":"p-good","name":"Qwen Real Key 2","kind":"realtime_qwen","endpointURL":"` + RealtimeURL + `","model":"` + RealtimeModel + `","secretRef":"provider:p-good:apiKey"}
	]}`
	if err := os.WriteFile(provPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	secrets := NewMemorySecretStore()
	if err := secrets.Set("provider:p-fake:apiKey", "sk-ws-INVALID-TEST-KEY"); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Set("provider:p-good:apiKey", "sk-ws-real-key-0000"); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	active, views := mgr.ListViews()
	if active != "p-good" {
		t.Fatalf("activeId = %q, want p-good", active)
	}
	for _, v := range views {
		if v.ID == "p-fake" {
			t.Fatal("placeholder profile stored via secretRef must be dropped on load")
		}
	}
	// The dropped profile is unknown to Activate.
	if _, err := mgr.Activate("p-fake"); err == nil {
		t.Fatal("Activate(p-fake) must fail for a dropped placeholder profile")
	}
	if got := mgr.ActiveID(); got != "p-good" {
		t.Fatalf("activeId changed to %q after refused activate", got)
	}
	// A secret that merely looks real (or is missing) keeps the profile listed.
	secrets2 := NewMemorySecretStore()
	if err := secrets2.Set("provider:p-fake:apiKey", "sk-ws-real-key-0000"); err != nil {
		t.Fatal(err)
	}
	mgr2, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          secrets2,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, views2 := mgr2.ListViews()
	found := false
	for _, v := range views2 {
		if v.ID == "p-fake" {
			found = true
		}
	}
	if !found {
		t.Fatal("profile with a real-looking stored secret must stay listed")
	}
}

// Activate re-checks the resolved secret: a profile whose placeholder key
// only lands in the secret store after load (or whose secret store is swapped
// in later) is refused and the active profile never changes.
func TestActivateRefusesPlaceholderResolvedFromSecretRef(t *testing.T) {
	dir := t.TempDir()
	provPath := filepath.Join(dir, "providers.json")
	raw := `{"version":1,"activeId":"p-good","profiles":[
		{"id":"p-late","name":"千问（Qwen）","kind":"realtime_qwen","endpointURL":"` + RealtimeURL + `","model":"` + RealtimeModel + `","secretRef":"provider:p-late:apiKey"},
		{"id":"p-good","name":"Qwen Real Key 2","kind":"realtime_qwen","endpointURL":"` + RealtimeURL + `","model":"` + RealtimeModel + `","secretRef":"provider:p-good:apiKey"}
	]}`
	if err := os.WriteFile(provPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	secrets := NewMemorySecretStore()
	if err := secrets.Set("provider:p-good:apiKey", "sk-ws-real-key-0000"); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The placeholder secret appears after load.
	if err := secrets.Set("provider:p-late:apiKey", "sk-ws-INVALID-TEST-KEY"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Activate("p-late"); !errors.Is(err, ErrPlaceholderAPIKey) {
		t.Fatalf("Activate(p-late) error = %v, want ErrPlaceholderAPIKey", err)
	}
	if got := mgr.ActiveID(); got != "p-good" {
		t.Fatalf("activeId changed to %q after refused activate", got)
	}
}
