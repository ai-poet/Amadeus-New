package config

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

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
