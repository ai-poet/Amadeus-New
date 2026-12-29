package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCloneVoiceID = "qwen-audio-3.1-tts-plus-alice-20261227-abc123"

func newCloneTestManager(t *testing.T, key string) (*ProviderManager, string, *MemorySecretStore) {
	t.Helper()
	dir := t.TempDir()
	provPath := filepath.Join(dir, "providers.json")
	secrets := NewMemorySecretStore()
	mgr, err := NewProviderManager(ProviderManagerOptions{
		ProvidersPath:    provPath,
		LegacyConfigPath: filepath.Join(dir, "missing.json"),
		Secrets:          secrets,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = key
	return mgr, provPath, secrets
}

func TestApplyVoiceCloneWritesProfileLocally(t *testing.T) {
	mgr, provPath, _ := newCloneTestManager(t, "")
	const key = "sk-ws-user-key-aaaa"
	view, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: key}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Activate(view.ID); err != nil {
		t.Fatal(err)
	}

	applied, err := mgr.ApplyVoiceClone(view.ID, "我的音色", testCloneVoiceID, "", "singapore", false)
	if err != nil {
		t.Fatalf("ApplyVoiceClone: %v", err)
	}
	if applied.TTSVoice != testCloneVoiceID || applied.TTSModel != QwenAudioCloneTTSModel || applied.TTSMode != TTSModeQwen {
		t.Fatalf("applied profile = voice=%q model=%q mode=%q", applied.TTSVoice, applied.TTSModel, applied.TTSMode)
	}
	if applied.VoiceClone == nil || applied.VoiceClone.VoiceID != testCloneVoiceID || applied.VoiceClone.Name != "我的音色" {
		t.Fatalf("voiceClone = %+v", applied.VoiceClone)
	}
	// Previous voice remembered for 「换回默认音色」.
	if applied.VoiceClone.PreviousVoice != TTSVoice || applied.VoiceClone.PreviousModel != TTSModel || applied.VoiceClone.PreviousTTSMode != TTSModeQwen {
		t.Fatalf("previous = %+v", applied.VoiceClone)
	}
	if applied.VoiceClone.KeyFingerprint != CloneKeyFingerprint(key) {
		t.Fatalf("keyFingerprint = %q", applied.VoiceClone.KeyFingerprint)
	}
	if applied.VoiceCloneRegion != "singapore" || applied.VoiceCloneKeyMismatch {
		t.Fatalf("region=%q mismatch=%v", applied.VoiceCloneRegion, applied.VoiceCloneKeyMismatch)
	}
	// The effective model the session will use is the clone model.
	if applied.TTSEffectiveModel != QwenAudioCloneTTSModel {
		t.Fatalf("ttsEffectiveModel = %q", applied.TTSEffectiveModel)
	}

	// Persisted in this machine's providers.json only (per-user local file)…
	raw, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatal(err)
	}
	var file ProfilesFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Profiles) != 1 || file.Profiles[0].TTSVoice != testCloneVoiceID || file.Profiles[0].TTSModel != QwenAudioCloneTTSModel || file.Profiles[0].VoiceClone == nil {
		t.Fatalf("providers.json = %s", raw)
	}
	if strings.Contains(string(raw), key) {
		t.Fatal("providers.json must not contain the plaintext API key")
	}
	// …and the clone voice never touches realtime sessionVoice (R-01).
	if strings.Contains(string(raw), "sessionVoice") {
		t.Fatalf("clone voice leaked into sessionVoice: %s", raw)
	}
	uCfg, err := mgr.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := uCfg.Llm.Config["voice"]; ok {
		t.Fatalf("llmCfg[voice] = %v, clone voice must not be the realtime session voice", uCfg.Llm.Config["voice"])
	}
	if uCfg.Tts.Config["voice"] != testCloneVoiceID || uCfg.Tts.Config["model"] != QwenAudioCloneTTSModel {
		t.Fatalf("session TTS = %+v", uCfg.Tts)
	}

	// The customization client config for this profile uses the stored key and region.
	cfgMap := mgr.TTSConfigForProfile(view.ID)
	if cfgMap == nil || cfgMap["api_key"] != key || cfgMap["region"] != "singapore" || cfgMap["voice"] != testCloneVoiceID || cfgMap["model"] != QwenAudioCloneTTSModel {
		t.Fatalf("TTSConfigForProfile = %+v", cfgMap)
	}

	// A second clone keeps the FIRST pre-clone voice as the restore target.
	second, err := mgr.ApplyVoiceClone(view.ID, "第二版", "qwen-audio-3.1-tts-plus-bob-20261228-def", "", "", false)
	if err != nil {
		t.Fatalf("second ApplyVoiceClone: %v", err)
	}
	if second.TTSVoice != "qwen-audio-3.1-tts-plus-bob-20261228-def" || second.VoiceClone.PreviousVoice != TTSVoice || second.VoiceClone.PreviousModel != TTSModel {
		t.Fatalf("second clone = %+v", second.VoiceClone)
	}

	// 换回默认音色 restores the original voice/model but remembers the clone.
	cleared, err := mgr.ClearVoiceClone(view.ID, false)
	if err != nil {
		t.Fatalf("ClearVoiceClone: %v", err)
	}
	if cleared.TTSVoice != TTSVoice || cleared.TTSModel != TTSModel || cleared.TTSMode != TTSModeQwen {
		t.Fatalf("cleared = voice=%q model=%q mode=%q", cleared.TTSVoice, cleared.TTSModel, cleared.TTSMode)
	}
	if cleared.VoiceClone == nil || cleared.VoiceClone.VoiceID == "" {
		t.Fatalf("clone should stay remembered for re-switching: %+v", cleared.VoiceClone)
	}
	// …and can be switched back to without re-cloning.
	again, err := mgr.ApplyVoiceClone(view.ID, cleared.VoiceClone.Name, cleared.VoiceClone.VoiceID, "", "singapore", false)
	if err != nil || again.TTSVoice != cleared.VoiceClone.VoiceID {
		t.Fatalf("re-apply: %v %+v", err, again)
	}
	// forget=true drops the remembered clone (after deleting it upstream).
	dropped, err := mgr.ClearVoiceClone(view.ID, true)
	if err != nil || dropped.VoiceClone != nil || dropped.TTSVoice != TTSVoice {
		t.Fatalf("forget: %v %+v", err, dropped)
	}
}

func TestApplyVoiceCloneKeyChangeFlagsMismatch(t *testing.T) {
	mgr, provPath, _ := newCloneTestManager(t, "")
	const keyA = "sk-ws-user-key-aaaa"
	view, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: keyA}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ApplyVoiceClone(view.ID, "alice", testCloneVoiceID, "", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ApplyVoiceClone(view.ID, "alice", testCloneVoiceID, "", "", false); err != nil {
		t.Fatal(err)
	}
	// Check mismatch under an explicit second key via raw file edit (simulate the same voice id stored with key B).
	raw, _ := os.ReadFile(provPath)
	var file ProfilesFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	// Key A → no mismatch; the stored key is a secret, so resolve via memory store.
	if file.Profiles[0].VoiceClone.KeyFingerprint != CloneKeyFingerprint(keyA) {
		t.Fatalf("fingerprint mismatch")
	}
	if CloneKeyFingerprint(keyA) == CloneKeyFingerprint("sk-ws-user-key-bbbb") {
		t.Fatal("different keys must have different fingerprints")
	}

	// Register a profile whose clone was created with key A but whose key is now key B.
	provB := filepath.Join(t.TempDir(), "providers.json")
	const keyB = "sk-ws-user-key-bbbb"
	rawB, _ := json.Marshal(ProfilesFile{Version: ProvidersVersion, ActiveID: "p-copy", Profiles: []ProviderProfile{{
		ID: "p-copy", Name: "副本", Kind: ProviderRealtimeQwen, APIKey: keyB,
		EndpointURL: RealtimeURL, Model: RealtimeModel, Dialect: "qwen", TTSMode: TTSModeQwen,
		TTSEndpointURL: TTSInferenceURL, TTSModel: QwenAudioCloneTTSModel, TTSVoice: testCloneVoiceID,
		VoiceClone: &VoiceCloneInfo{VoiceID: testCloneVoiceID, Name: "alice", KeyFingerprint: CloneKeyFingerprint(keyA), PreviousVoice: TTSVoice},
	}}})
	if err := os.WriteFile(provB, rawB, 0o600); err != nil {
		t.Fatal(err)
	}
	mgrB, err := NewProviderManager(ProviderManagerOptions{ProvidersPath: provB, LegacyConfigPath: filepath.Join(t.TempDir(), "missing.json"), Secrets: NewMemorySecretStore()})
	if err != nil {
		t.Fatal(err)
	}
	_, views := mgrB.ListViews()
	for _, v := range views {
		if v.ID == "p-copy" && !v.VoiceCloneKeyMismatch {
			t.Fatalf("copied profile with a different key must flag voiceCloneKeyMismatch: %+v", v)
		}
	}
}

func TestApplyVoiceCloneFailuresLeaveConfigIntact(t *testing.T) {
	mgr, provPath, _ := newCloneTestManager(t, "")
	const key = "sk-ws-user-key-aaaa"
	view, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: key}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := mgr.ApplyVoiceClone(view.ID, "x", "", "", "", false); err == nil {
		t.Fatal("empty voice id must be rejected")
	}
	if _, err := mgr.ApplyVoiceClone("p-missing", "x", testCloneVoiceID, "", "", false); err == nil {
		t.Fatal("unknown profile must be rejected")
	}
	if _, err := mgr.ApplyVoiceClone(BuiltinCloudOfficialID, "x", testCloneVoiceID, "", "", false); err == nil {
		t.Fatal("cloud profile cannot take a local clone voice")
	}
	// New profile without any key cannot take a clone voice.
	if _, err := mgr.ApplyVoiceClone("p-new-no-key", "新方案", testCloneVoiceID, "", "", true); err == nil {
		t.Fatal("profile without API key must be rejected")
	}
	after, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("failed clone attempts must not modify providers.json:\nbefore=%s\nafter=%s", before, after)
	}

	// A profile whose stored secret is a placeholder key is refused and the
	// file stays untouched.
	dir2 := t.TempDir()
	prov2 := filepath.Join(dir2, "providers.json")
	if err := os.WriteFile(prov2, []byte(`{"version":1,"activeId":"p-ph","profiles":[{"id":"p-ph","name":"占位","kind":"realtime_qwen","endpointURL":"`+RealtimeURL+`","model":"`+RealtimeModel+`","secretRef":"provider:p-ph:apiKey"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	secrets2 := NewMemorySecretStore()
	if err := secrets2.Set("provider:p-ph:apiKey", "sk-ws-real-looking-0001"); err != nil {
		t.Fatal(err)
	}
	mgrPh, err := NewProviderManager(ProviderManagerOptions{ProvidersPath: prov2, LegacyConfigPath: filepath.Join(dir2, "missing.json"), Secrets: secrets2})
	if err != nil {
		t.Fatal(err)
	}
	beforePh, _ := os.ReadFile(prov2)
	if err := secrets2.Set("provider:p-ph:apiKey", "sk-ws-INVALID-TEST-KEY"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgrPh.ApplyVoiceClone("p-ph", "x", testCloneVoiceID, "", "", false); err == nil {
		t.Fatal("placeholder key must be refused")
	}
	afterPh, _ := os.ReadFile(prov2)
	if string(beforePh) != string(afterPh) {
		t.Fatalf("refused clone modified providers.json:\n%s", afterPh)
	}
	// The original profile is untouched.
	got, ok := mgr.GetResolved(view.ID)
	if !ok || got.TTSVoice != TTSVoice || got.TTSModel != TTSModel || got.VoiceClone != nil {
		t.Fatalf("profile changed after failed attempts: %+v", got)
	}

	// create=true without a saved profile has no way to resolve the key → refused,
	// and still nothing is written to providers.json.
	beforeCreate, _ := os.ReadFile(provPath)
	if _, err := mgr.ApplyVoiceClone("p-new-ok", "新千问", testCloneVoiceID, "", "beijing", true); err == nil {
		t.Fatal("create=true without a stored key must be refused")
	}
	afterCreate, _ := os.ReadFile(provPath)
	if string(beforeCreate) != string(afterCreate) {
		t.Fatal("refused create must not modify providers.json")
	}
}

func TestCloneVoicePairsWithCloneModel(t *testing.T) {
	// A cloned voice must never be left on a CosyVoice model.
	p := ApplyProviderDefaults(ProviderProfile{Kind: ProviderRealtimeQwen, APIKey: "sk-ws-real-key-0000", TTSVoice: testCloneVoiceID, TTSModel: "cosyvoice-v3-flash"})
	if p.TTSModel != QwenAudioCloneTTSModel {
		t.Fatalf("defaults ttsModel = %q, want %q", p.TTSModel, QwenAudioCloneTTSModel)
	}
	u, err := p.ToUserConfig()
	if err != nil {
		t.Fatal(err)
	}
	if u.Tts.Config["model"] != QwenAudioCloneTTSModel || u.Tts.Config["voice"] != testCloneVoiceID {
		t.Fatalf("TTS config = %+v", u.Tts.Config)
	}
	if _, ok := u.Llm.Config["voice"]; ok {
		t.Fatal("clone voice leaked into the realtime session voice")
	}
	// qwenTTSModelForVoice recognizes the private qwen-audio-... prefix even when the model was left blank.
	if got := qwenTTSModelForVoice("", testCloneVoiceID); got != QwenAudioCloneTTSModel {
		t.Fatalf("qwenTTSModelForVoice(blank, clone) = %q", got)
	}
	if got := qwenTTSModelForVoice("cosyvoice-v3-flash", testCloneVoiceID); got != QwenAudioCloneTTSModel {
		t.Fatalf("qwenTTSModelForVoice(cosyvoice, clone) = %q", got)
	}
	// Public voices keep the previous behavior.
	if got := qwenTTSModelForVoice("", "longanyang"); got != TTSModel {
		t.Fatalf("qwenTTSModelForVoice(blank, public) = %q", got)
	}
	if got := qwenTTSModelForVoice("cosyvoice-v3-flash", "longanyang"); got != "cosyvoice-v3-flash" {
		t.Fatalf("qwenTTSModelForVoice(explicit, public) = %q", got)
	}
	if !isCloneTTSVoice(testCloneVoiceID) || isCloneTTSVoice("longanyang") {
		t.Fatal("isCloneTTSVoice misclassified")
	}
}

func TestCloneRegionPersistsAcrossReload(t *testing.T) {
	mgr, provPath, secrets := newCloneTestManager(t, "")
	view, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: "sk-ws-user-key-aaaa"}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ApplyVoiceClone(view.ID, "alice", testCloneVoiceID, "", "Singapore", false); err != nil {
		t.Fatal(err)
	}
	// Reload with the same secret store (providers.json + secrets.json on this machine).
	mgr2, err := NewProviderManager(ProviderManagerOptions{ProvidersPath: provPath, LegacyConfigPath: filepath.Join(t.TempDir(), "missing.json"), Secrets: secrets})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := mgr2.GetResolved(view.ID)
	if !ok || got.VoiceClone == nil || got.VoiceClone.Region != "singapore" || got.VoiceCloneRegion != "singapore" || got.TTSVoice != testCloneVoiceID {
		t.Fatalf("reloaded profile = %+v", got)
	}
	cfgMap := mgr2.TTSConfigForProfile(view.ID)
	if cfgMap == nil || cfgMap["region"] != "singapore" {
		t.Fatalf("reloaded TTS config = %+v", cfgMap)
	}
}

func TestLegacyRegionKeyLoads(t *testing.T) {
	dir := t.TempDir()
	provPath := filepath.Join(dir, "providers.json")
	raw := `{"version":1,"activeId":"p-r","profiles":[{"id":"p-r","name":"千问","kind":"realtime_qwen","endpointURL":"` + RealtimeURL + `","model":"` + RealtimeModel + `","apiKey":"sk-ws-real-key-0000","region":"singapore"}]}`
	if err := os.WriteFile(provPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := NewProviderManager(ProviderManagerOptions{ProvidersPath: provPath, LegacyConfigPath: filepath.Join(dir, "missing.json"), Secrets: NewMemorySecretStore()})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := mgr.GetResolved("p-r")
	if !ok || got.VoiceCloneRegion != "singapore" {
		t.Fatalf("legacy region not loaded: %+v", got)
	}
	cfgMap := mgr.TTSConfigForProfile("p-r")
	if cfgMap == nil || cfgMap["region"] != "singapore" {
		t.Fatalf("TTSConfigForProfile = %+v", cfgMap)
	}
}

// A draft clone saved through Upsert (the editor flowing a not-yet-saved
// clone into PUT /api/system/providers) keeps the server-owned fingerprint and
// is not flagged as a key mismatch; a copy with a different key is — until the
// fingerprint is re-stamped for the copy's own key.
func TestUpsertDraftCloneKeepsFingerprint(t *testing.T) {
	mgr, _, _ := newCloneTestManager(t, "")
	const keyA = "sk-ws-user-key-aaaa"
	view, err := mgr.Upsert(ProviderProfile{Kind: ProviderRealtimeQwen, Name: "千问（Qwen）", APIKey: keyA}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ApplyVoiceClone(view.ID, "alice", testCloneVoiceID, "", "", false); err != nil {
		t.Fatal(err)
	}
	// The editor re-saves the same profile with a client-side draft clone (no
	// fingerprint) and no apiKey (kept via secretRef).
	in := ProviderProfile{
		ID: view.ID, Kind: ProviderRealtimeQwen, Name: "千问（Qwen）",
		TTSMode: TTSModeQwen, TTSModel: QwenAudioCloneTTSModel, TTSVoice: testCloneVoiceID,
		VoiceClone: &VoiceCloneInfo{VoiceID: testCloneVoiceID, Name: "alice", TargetModel: QwenAudioCloneTTSModel, Region: "beijing"},
	}
	saved, err := mgr.Upsert(in, UpsertOptions{})
	if err != nil {
		t.Fatalf("Upsert draft clone: %v", err)
	}
	if saved.VoiceClone == nil || saved.VoiceClone.KeyFingerprint != CloneKeyFingerprint(keyA) {
		t.Fatalf("fingerprint lost on re-save: %+v", saved.VoiceClone)
	}
	if saved.VoiceCloneKeyMismatch {
		t.Fatal("re-saving the same profile must not flag a key mismatch")
	}

	// A copy (new ID) with a different key: the draft clone carried no
	// fingerprint, so the copy stamps it for its own key.
	copyView, err := mgr.Upsert(ProviderProfile{
		Kind: ProviderRealtimeQwen, Name: "千问 副本", APIKey: "sk-ws-user-key-bbbb",
		TTSMode: TTSModeQwen, TTSModel: QwenAudioCloneTTSModel, TTSVoice: testCloneVoiceID,
		VoiceClone: &VoiceCloneInfo{VoiceID: testCloneVoiceID, Name: "alice"},
	}, UpsertOptions{})
	if err != nil {
		t.Fatalf("Upsert copy: %v", err)
	}
	if copyView.VoiceCloneKeyMismatch || copyView.VoiceClone.KeyFingerprint != CloneKeyFingerprint("sk-ws-user-key-bbbb") {
		t.Fatalf("copy should be stamped for its own key: %+v", copyView.VoiceClone)
	}

	// Editing the copy's key later flags the mismatch (the clone is key A's).
	const keyC = "sk-ws-user-key-cccc"
	edited, err := mgr.Upsert(ProviderProfile{
		ID: copyView.ID, Kind: ProviderRealtimeQwen, Name: "千问 副本", APIKey: keyC,
		TTSMode: TTSModeQwen, TTSModel: QwenAudioCloneTTSModel, TTSVoice: testCloneVoiceID,
		VoiceClone: &VoiceCloneInfo{VoiceID: testCloneVoiceID, Name: "alice"},
	}, UpsertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !edited.VoiceCloneKeyMismatch {
		t.Fatalf("changing the key must flag the clone voice as mismatched: %+v", edited.VoiceClone)
	}
}

func TestApplyVoiceCloneForChatAndOpenAIRealtimeWithQwenTTS(t *testing.T) {
	mgr, _, _ := newCloneTestManager(t, "")
	const qwenTTSKey = "sk-ws-qwen-tts-key-0001"

	// chat_openai (e.g. DeepSeek) using independent Qwen TTS key.
	chatView, err := mgr.Upsert(ProviderProfile{
		Kind:        ProviderChatOpenAI,
		Name:        "DeepSeek + Qwen TTS",
		EndpointURL: "https://api.deepseek.com/v1",
		Model:       "deepseek-chat",
		APIKey:      "sk-deepseek-key-0001",
		TTSMode:     TTSModeQwen,
		TTSAPIKey:   qwenTTSKey,
	}, UpsertOptions{})
	if err != nil {
		t.Fatalf("Upsert chat_openai: %v", err)
	}
	appliedChat, err := mgr.ApplyVoiceClone(chatView.ID, "Amadeus 牧濑红莉栖", testCloneVoiceID, "", "beijing", false)
	if err != nil {
		t.Fatalf("ApplyVoiceClone chat_openai: %v", err)
	}
	if appliedChat.TTSMode != TTSModeQwen || appliedChat.TTSModel != QwenAudioCloneTTSModel || appliedChat.TTSVoice != testCloneVoiceID {
		t.Fatalf("chat_openai after clone = %+v", appliedChat)
	}
	if appliedChat.VoiceClone == nil || appliedChat.VoiceClone.KeyFingerprint != CloneKeyFingerprint(qwenTTSKey) || appliedChat.VoiceCloneKeyMismatch {
		t.Fatalf("chat_openai voiceClone = %+v mismatch=%v", appliedChat.VoiceClone, appliedChat.VoiceCloneKeyMismatch)
	}

	// realtime_openai using independent Qwen TTS key.
	rtView, err := mgr.Upsert(ProviderProfile{
		Kind:      ProviderRealtimeOpenAI,
		Name:      "OpenAI Realtime + Qwen TTS",
		APIKey:    "sk-openai-key-0001",
		TTSMode:   TTSModeQwen,
		TTSAPIKey: qwenTTSKey,
	}, UpsertOptions{})
	if err != nil {
		t.Fatalf("Upsert realtime_openai: %v", err)
	}
	appliedRT, err := mgr.ApplyVoiceClone(rtView.ID, "Amadeus 牧濑红莉栖", testCloneVoiceID, "", "beijing", false)
	if err != nil {
		t.Fatalf("ApplyVoiceClone realtime_openai: %v", err)
	}
	if appliedRT.TTSMode != TTSModeQwen || appliedRT.TTSModel != QwenAudioCloneTTSModel || appliedRT.TTSVoice != testCloneVoiceID {
		t.Fatalf("realtime_openai after clone = %+v", appliedRT)
	}
	if appliedRT.VoiceClone == nil || appliedRT.VoiceClone.KeyFingerprint != CloneKeyFingerprint(qwenTTSKey) || appliedRT.VoiceCloneKeyMismatch {
		t.Fatalf("realtime_openai voiceClone = %+v mismatch=%v", appliedRT.VoiceClone, appliedRT.VoiceCloneKeyMismatch)
	}
	if _, err := mgr.Activate(rtView.ID); err != nil {
		t.Fatal(err)
	}
	uCfg, err := mgr.GetUserConfigWithContext(t.Context(), UserConfigRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if uCfg.Tts.Provider != "qwen_audio_tts" || uCfg.Tts.Config["voice"] != testCloneVoiceID || uCfg.Tts.Config["model"] != QwenAudioCloneTTSModel || uCfg.Tts.Config["api_key"] != qwenTTSKey {
		t.Fatalf("realtime_openai session TTS = %+v", uCfg.Tts)
	}
	if _, leaked := uCfg.Llm.Config["voice"]; leaked {
		t.Fatalf("clone voice leaked into realtime_openai sessionVoice: %+v", uCfg.Llm.Config)
	}
}

