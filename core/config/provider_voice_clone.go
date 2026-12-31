package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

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
