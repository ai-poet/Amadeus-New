package appserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/providers/openaichat"
)

// BackendChangedEvent is broadcast when the active ProviderProfile changes.
type BackendChangedEvent struct {
	Mode               string              `json:"mode"`
	ProfileID          string              `json:"profileId"`
	ProfileName        string              `json:"profileName"`
	Kind               config.ProviderKind `json:"kind"`
	SupportsVoiceInput bool                `json:"supportsVoiceInput"`
	SupportsTTS        bool                `json:"supportsTts"`
	TTSMode            config.TTSMode      `json:"ttsMode,omitempty"`
	AutoLogin          bool                `json:"autoLogin"`
}

// ProviderTestResult reports the result of POST /api/system/providers/test.
type ProviderTestResult struct {
	OK         bool     `json:"ok"`
	LatencyMS  int64    `json:"latencyMs"`
	Message    string   `json:"message"`
	StatusCode int      `json:"statusCode,omitempty"`
	Version    string   `json:"version,omitempty"`
	Models     []string `json:"models,omitempty"`
	// KeyHash fingerprints the API key the probe actually used (never the key
	// itself). The editor echoes it back as draft.expectedKeyHash on save so
	// the server can tell whether the saved key is the untested draft the
	// user just saw rejected (R-03: a 401 placeholder key must not be saved
	// and activated).
	KeyHash string `json:"keyHash,omitempty"`
}

// keyFingerprint returns a short, non-reversible fingerprint of an API key.
// Empty keys return "". It is safe to expose to the local WebView.
func keyFingerprint(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("amadeus-provider-key-fingerprint:" + k))
	return hex.EncodeToString(sum[:8])
}

// providerAuthFailure records the latest confirmed authentication failure of
// a profile's key. It is keyed by profile ID + key fingerprint + endpoint so
// that editing the key or endpoint clears the block implicitly.
type providerAuthFailure struct {
	keyHash    string
	endpoint   string
	statusCode int
	message    string
	at         time.Time
}

func (h *Handler) recordAuthFailure(profileID, key, endpoint string, status int, msg string) {
	fp := keyFingerprint(key)
	if profileID == "" || fp == "" || !isAuthFailureStatus(status) {
		return
	}
	h.mu.Lock()
	if h.authFailures == nil {
		h.authFailures = make(map[string]providerAuthFailure)
	}
	h.authFailures[profileID] = providerAuthFailure{
		keyHash:    fp,
		endpoint:   strings.TrimSpace(endpoint),
		statusCode: status,
		message:    msg,
		at:         time.Now(),
	}
	h.mu.Unlock()
}

func (h *Handler) clearAuthFailure(profileID string) {
	h.mu.Lock()
	delete(h.authFailures, profileID)
	h.mu.Unlock()
}

func isAuthFailureStatus(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// authFailureMessage explains why a profile with a rejected key cannot be
// saved or activated, naming the endpoint so the user can see which service
// rejected the key.
func authFailureMessage(f providerAuthFailure, endpoint string) string {
	if f.statusCode == http.StatusForbidden {
		return "该 API Key 未通过鉴权（HTTP 403），无法保存启用：" + strings.TrimSpace(f.message)
	}
	return "该 API Key 未通过鉴权（HTTP 401），无法保存启用：请检查 API Key、接口地址（" + endpoint + "）与模型名"
}

type providersListResponse struct {
	ActiveID      string                       `json:"activeId"`
	ActiveMode    string                       `json:"activeMode"`
	ActiveProfile *config.ProviderProfileView  `json:"activeProfile,omitempty"`
	Profiles      []config.ProviderProfileView `json:"profiles"`
	Presets       []config.ProviderPreset      `json:"presets"`
}

func (h *Handler) syncFromActiveProfile(emit bool) BackendChangedEvent {
	return h.syncFromActiveProfileWith(emit, true)
}

// syncFromActiveProfileWith refreshes the handler's view of the active
// profile. closeConns=false is used when the caller has already closed the
// active sockets (or when nothing that affects an open socket changed).
func (h *Handler) syncFromActiveProfileWith(emit, closeConns bool) BackendChangedEvent {
	if h.providers == nil {
		mode := h.ActiveBackendMode()
		return BackendChangedEvent{
			Mode:               mode,
			ProfileID:          "",
			ProfileName:        mode,
			SupportsVoiceInput: true,
			SupportsTTS:        true,
			AutoLogin:          mode == BackendModeLocal,
		}
	}

	active := h.providers.ActiveProfile()
	isCloud := active.Kind.IsCloudKind()
	nextMode := BackendModeLocal
	if isCloud {
		nextMode = BackendModeCloud
	}

	h.mu.Lock()
	prevMode := h.activeMode
	prevProfileID := h.activeProfileID
	prevMgr := h.cloudManagerURL
	prevWS := h.cloudWSURL
	prevKeyHash := h.activeKeyHash
	prevEndpoint := h.activeEndpoint
	prevTTSHash := h.activeTTSKeyHash

	h.configuredMode = nextMode
	h.activeMode = nextMode
	h.activeProfileID = active.ID
	h.activeProfileName = active.Name
	h.activeProfileKind = active.Kind
	h.activeKeyHash = keyFingerprint(active.APIKey)
	h.activeTTSKeyHash = keyFingerprint(firstNonEmpty(active.TTSAPIKey, active.APIKey))
	h.activeEndpoint = active.EndpointURL
	h.supportsVoiceInput = active.SupportsVoiceInput()
	h.supportsTTS = active.SupportsTTS()
	h.activeTTSMode = active.EffectiveTTSMode()

	if isCloud {
		if strings.TrimSpace(active.ManagerURL) != "" {
			h.cloudManagerURL = strings.TrimRight(strings.TrimSpace(active.ManagerURL), "/")
		}
		if strings.TrimSpace(active.WSURL) != "" {
			h.cloudWSURL = strings.TrimSpace(active.WSURL)
		}
	} else {
		if cfg, err := h.providers.GetUserConfigWithContext(context.Background(), config.UserConfigRequest{
			DeviceID: localDeviceID,
			AgentID:  localAgentID,
		}); err == nil {
			if name := strings.TrimSpace(cfg.RoleName); name != "" {
				h.agentName = name
			}
			h.sysPrompt = cfg.SystemPrompt
			h.llmModel = cfg.Llm.Model
			h.ttsModel = ""
			h.ttsVoice = ""
			if cfg.Tts.Config != nil {
				if m, ok := cfg.Tts.Config["model"].(string); ok {
					h.ttsModel = m
				}
				if v, ok := cfg.Tts.Config["voice"].(string); ok {
					h.ttsVoice = v
				}
			}
			if nick := strings.TrimSpace(cfg.UserProfile.Nickname); nick != "" {
				h.user.Nickname = nick
			}
			if skin, err := config.NormalizeSkin(cfg.Skin); err == nil {
				h.skin = skin
			}
		}
	}

	// Only a change that alters what an open upstream socket would be
	// handshaking with warrants tearing sockets down. Renaming a profile or
	// re-saving the same key/endpoint must leave the live session alone (R-02:
	// the black stage after saving a provider came from cutting every socket
	// and re-handshaking with a half-applied profile).
	changed := prevMode != h.activeMode || prevProfileID != h.activeProfileID ||
		prevMgr != h.cloudManagerURL || prevWS != h.cloudWSURL ||
		prevKeyHash != h.activeKeyHash || prevEndpoint != h.activeEndpoint ||
		prevTTSHash != h.activeTTSKeyHash
	cb := h.onBackendChanged
	ev := BackendChangedEvent{
		Mode:               h.activeMode,
		ProfileID:          h.activeProfileID,
		ProfileName:        h.activeProfileName,
		Kind:               h.activeProfileKind,
		SupportsVoiceInput: h.supportsVoiceInput,
		SupportsTTS:        h.supportsTTS,
		TTSMode:            h.activeTTSMode,
		AutoLogin:          h.activeMode == BackendModeLocal,
	}
	h.mu.Unlock()

	if closeConns && (emit || changed) {
		h.closeActiveWSConns()
	}
	if emit && cb != nil {
		cb(ev)
	}
	return ev
}

// ActiveBackendEvent returns the current active backend snapshot in event form.
func (h *Handler) ActiveBackendEvent() BackendChangedEvent {
	h.mu.RLock()
	defer h.mu.RUnlock()
	mode := h.activeMode
	if mode == "" {
		mode = BackendModeLocal
	}
	return BackendChangedEvent{
		Mode:               mode,
		ProfileID:          h.activeProfileID,
		ProfileName:        h.activeProfileName,
		Kind:               h.activeProfileKind,
		SupportsVoiceInput: h.supportsVoiceInput,
		SupportsTTS:        h.supportsTTS,
		TTSMode:            h.activeTTSMode,
		AutoLogin:          mode == BackendModeLocal,
	}
}

// ActiveBackendEvent returns the current active backend snapshot in event form.
func (s *Server) ActiveBackendEvent() BackendChangedEvent {
	return s.handler.ActiveBackendEvent()
}

func (h *Handler) handleProviders(w http.ResponseWriter, r *http.Request, sub string) {
	if h.providers == nil {
		writeSystemError(w, http.StatusServiceUnavailable, "provider manager unavailable")
		return
	}

	switch {
	case (sub == "/providers" || sub == "/providers/") && r.Method == http.MethodGet:
		writeSystem(w, http.StatusOK, h.buildProvidersListResponse())
		return

	case (sub == "/providers" || sub == "/providers/") && r.Method == http.MethodPut:
		var req struct {
			config.ProviderProfile
			ClearAPIKey    bool `json:"clearApiKey"`
			ClearTTSAPIKey bool `json:"clearTtsApiKey"`
			ClearSTTAPIKey bool `json:"clearSttApiKey"`
			Activate       bool `json:"activate"`
			// ExpectedKeyHash is the fingerprint of the key the editor tested
			// (echoed from ProviderTestResult.KeyHash). A non-empty value that
			// disagrees with the key actually being saved means the draft has
			// an untested key; combined with a rejected tested key this is how
			// the 401 placeholder key is refused before it is persisted.
			ExpectedKeyHash string `json:"expectedKeyHash,omitempty"`
		}
		if err := decodeJSONBody(r, &req); err != nil {
			writeSystemError(w, http.StatusBadRequest, "invalid provider payload")
			return
		}
		if msg := h.draftAuthBlockMessage(req.ProviderProfile, req.ExpectedKeyHash); msg != "" {
			writeSystemError(w, http.StatusBadRequest, msg)
			return
		}
		view, err := h.providers.Upsert(req.ProviderProfile, config.UpsertOptions{
			ClearAPIKey:    req.ClearAPIKey,
			ClearTTSAPIKey: req.ClearTTSAPIKey,
			ClearSTTAPIKey: req.ClearSTTAPIKey,
		})
		if err != nil {
			writeSystemError(w, http.StatusBadRequest, err.Error())
			return
		}
		wasActive := h.providers.ActiveID() == view.ID
		if req.Activate {
			// R-03: a profile whose key is known to be rejected cannot be
			// switched to. The profile itself was saved above (so the user's
			// draft is not lost) but stays inactive with a clear reason.
			if msg := h.activationBlockMessage(view.ID, view.APIKeyMasked, ""); msg != "" {
				writeSystemError(w, http.StatusBadRequest, msg)
				return
			}
		}
		var ev *BackendChangedEvent
		switch {
		case req.Activate:
			if _, err := h.providers.Activate(view.ID); err != nil {
				writeSystemError(w, http.StatusInternalServerError, err.Error())
				return
			}
			e := h.syncFromActiveProfile(true)
			ev = &e
		case wasActive:
			// Re-saving the active profile: only cut live sockets when the
			// handshake-relevant parts (key, endpoint) actually changed.
			e := h.syncFromActiveProfileWith(true, false)
			ev = &e
		}
		resp := h.buildProvidersListResponse()
		writeSystem(w, http.StatusOK, map[string]any{
			"profile":       view,
			"activeId":      resp.ActiveID,
			"activeMode":    resp.ActiveMode,
			"activeProfile": resp.ActiveProfile,
			"profiles":      resp.Profiles,
			"backend":       ev,
		})
		return

	case sub == "/providers/activate" && r.Method == http.MethodPost:
		var req struct {
			ID string `json:"id"`
		}
		if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.ID) == "" {
			writeSystemError(w, http.StatusBadRequest, "id is required")
			return
		}
		if msg := h.activationBlockMessage(req.ID, "", ""); msg != "" {
			writeSystemError(w, http.StatusBadRequest, msg)
			return
		}
		if _, err := h.providers.Activate(req.ID); err != nil {
			writeSystemError(w, http.StatusBadRequest, err.Error())
			return
		}
		ev := h.syncFromActiveProfile(true)
		resp := h.buildProvidersListResponse()
		writeSystem(w, http.StatusOK, map[string]any{
			"activeId":      resp.ActiveID,
			"activeMode":    resp.ActiveMode,
			"activeProfile": resp.ActiveProfile,
			"profiles":      resp.Profiles,
			"backend":       ev,
		})
		return

	case sub == "/providers/test" && r.Method == http.MethodPost:
		var draft config.ProviderProfile
		if err := decodeJSONBody(r, &draft); err != nil {
			writeSystemError(w, http.StatusBadRequest, "invalid provider test payload")
			return
		}
		res := h.testProviderConnectivity(r.Context(), draft)
		writeSystem(w, http.StatusOK, res)
		return

	case strings.HasPrefix(sub, "/providers/") && r.Method == http.MethodDelete:
		id := strings.TrimSpace(strings.TrimPrefix(sub, "/providers/"))
		if id == "" || strings.Contains(id, "/") {
			writeSystemError(w, http.StatusNotFound, "not found")
			return
		}
		activeChanged, err := h.providers.Delete(id)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeSystemError(w, http.StatusNotFound, "方案不存在")
				return
			}
			writeSystemError(w, http.StatusBadRequest, err.Error())
			return
		}
		if activeChanged {
			h.syncFromActiveProfile(true)
		}
		writeSystem(w, http.StatusOK, h.buildProvidersListResponse())
		return

	default:
		writeSystemError(w, http.StatusNotFound, "not found")
		return
	}
}

func (h *Handler) buildProvidersListResponse() providersListResponse {
	activeID, views := h.providers.ListViews()
	var activeView *config.ProviderProfileView
	for i := range views {
		if views[i].ID == activeID {
			v := views[i]
			activeView = &v
			break
		}
	}
	return providersListResponse{
		ActiveID:      activeID,
		ActiveMode:    h.ActiveBackendMode(),
		ActiveProfile: activeView,
		Profiles:      views,
		Presets:       h.providers.Presets(),
	}
}

func (h *Handler) testProviderConnectivity(parentCtx context.Context, draft config.ProviderProfile) ProviderTestResult {
	// If testing an existing saved profile (or a draft with an existing ID and
	// blank apiKey), hydrate its stored fields/keys so users can test without
	// re-entering their API key.
	storedKey := ""
	if id := strings.TrimSpace(draft.ID); id != "" && h.providers != nil {
		if stored, ok := h.providers.GetResolved(id); ok {
			storedKey = stored.APIKey
			if draft.Kind == "" {
				draft = stored
			} else {
				if strings.TrimSpace(draft.APIKey) == "" {
					draft.APIKey = stored.APIKey
				}
				if strings.TrimSpace(draft.TTSAPIKey) == "" {
					draft.TTSAPIKey = stored.TTSAPIKey
				}
				if strings.TrimSpace(draft.ManagerURL) == "" {
					draft.ManagerURL = stored.ManagerURL
				}
				if strings.TrimSpace(draft.WSURL) == "" {
					draft.WSURL = stored.WSURL
				}
				if strings.TrimSpace(draft.EndpointURL) == "" {
					draft.EndpointURL = stored.EndpointURL
				}
				if strings.TrimSpace(draft.Model) == "" {
					draft.Model = stored.Model
				}
				if strings.TrimSpace(draft.Dialect) == "" {
					draft.Dialect = stored.Dialect
				}
				if len(draft.ExtraHeaders) == 0 && len(stored.ExtraHeaders) > 0 {
					draft.ExtraHeaders = stored.ExtraHeaders
				}
			}
		}
	}
	if strings.TrimSpace(draft.Name) == "" {
		draft.Name = "test-draft"
	}
	draft = config.ApplyProviderDefaults(draft)
	var res ProviderTestResult
	probedKey := strings.TrimSpace(draft.APIKey)
	if err := draft.Validate(true); err != nil {
		res = ProviderTestResult{OK: false, Message: err.Error()}
	} else {
		if draft.Kind == config.ProviderCloudOfficial {
			if strings.TrimSpace(draft.ManagerURL) == "" {
				draft.ManagerURL = h.cloudManagerURLForTest()
			}
			if strings.TrimSpace(draft.WSURL) == "" {
				draft.WSURL = DefaultCloudWSURL
			}
		}
		ctx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
		switch draft.Kind {
		case config.ProviderCloudOfficial:
			res = h.probeCloud(ctx, draft.ManagerURL)
		case config.ProviderRealtimeQwen, config.ProviderRealtimeOpenAI:
			res = h.probeRealtime(ctx, draft)
		case config.ProviderChatOpenAI:
			res = h.probeChatOpenAI(ctx, draft)
		default:
			res = ProviderTestResult{OK: false, Message: fmt.Sprintf("不支持的 Provider 类型: %s", draft.Kind)}
		}
		cancel()
	}
	// Fingerprint exactly what the user is looking at: the key the probe
	// actually used (possibly the stored one when the form left it blank).
	res.KeyHash = keyFingerprint(probedKey)

	// R-03: remember a rejected key and forget one that just worked, so a
	// profile whose key answered 401 can neither be saved nor activated until
	// the key (or endpoint) changes.
	profileID := strings.TrimSpace(draft.ID)
	endpoint := strings.TrimSpace(draft.EndpointURL)
	if profileID != "" {
		if !res.OK && isAuthFailureStatus(res.StatusCode) && res.KeyHash != "" {
			h.recordAuthFailure(profileID, probedKey, endpoint, res.StatusCode, res.Message)
		} else if res.OK {
			h.clearAuthFailure(profileID)
		}
		_ = storedKey
	}
	return res
}

// recordCloudAuthFailure remembers a 401/403 answer to a cloud WebSocket dial
// (the cloud token is rejected by the manager/WS host), so the status
// endpoint can explain the failure instead of singing it as a transient
// handshake error (R-02).
func (h *Handler) recordCloudAuthFailure(authorization, wsURL string, status int, msg string) {
	if !isAuthFailureStatus(status) {
		return
	}
	token := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(authorization), "Bearer"))
	h.cloudAuthMu.Lock()
	h.cloudAuthFailure = providerAuthFailure{
		keyHash:    keyFingerprint(token),
		endpoint:   strings.TrimSpace(wsURL),
		statusCode: status,
		message:    msg,
		at:         time.Now(),
	}
	h.cloudAuthMu.Unlock()
}

// LastCloudAuthFailure reports the latest rejected cloud WebSocket dial, if any.
func (h *Handler) LastCloudAuthFailure() (status int, endpoint string, ok bool) {
	h.cloudAuthMu.RLock()
	defer h.cloudAuthMu.RUnlock()
	if h.cloudAuthFailure.statusCode == 0 {
		return 0, "", false
	}
	return h.cloudAuthFailure.statusCode, h.cloudAuthFailure.endpoint, true
}

// LastAuthFailure reports whether the active profile's current key was
// confirmed rejected (HTTP 401/403) and why. The frontend uses it to stop
// singing a handshake 401 as a transient error while an editor is still
// fixing the key (R-02).
func (h *Handler) LastAuthFailure() (status int, message string, ok bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	f, has := h.authFailures[h.activeProfileID]
	if !has || (h.activeKeyHash != "" && f.keyHash != h.activeKeyHash) {
		return 0, "", false
	}
	return f.statusCode, authFailureMessage(f, h.activeEndpoint), true
}

// draftAuthBlockMessage refuses to persist a draft whose key is known to be
// rejected: either the probe for the key being saved answered 401/403
// (tracked per profile ID), or the editor reports a rejected test for the
// very key it is submitting (expectedKeyHash == fingerprint(key)). Returns ""
// when saving is allowed.
func (h *Handler) draftAuthBlockMessage(draft config.ProviderProfile, expectedKeyHash string) string {
	key := strings.TrimSpace(draft.APIKey)
	keyHash := keyFingerprint(key)
	if keyHash == "" {
		// Editing a saved profile without re-entering the key: the stored
		// key is what will be kept, so evaluate the block against it.
		if stored, ok := h.providers.GetResolved(strings.TrimSpace(draft.ID)); ok && draft.ID != "" {
			key = strings.TrimSpace(stored.APIKey)
			keyHash = keyFingerprint(key)
		}
	}
	if keyHash == "" {
		return ""
	}
	// The draft may leave the endpoint blank (qwen defaults fill it in when
	// saved). Resolve the endpoint the profile will actually use.
	resolvedDraft := config.ApplyProviderDefaults(draft)
	endpoint := strings.TrimSpace(resolvedDraft.EndpointURL)
	expected := strings.TrimSpace(expectedKeyHash)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, f := range h.authFailures {
		if f.keyHash != keyHash {
			continue
		}
		// The key was confirmed rejected for this very endpoint (or the
		// editor explicitly reports the rejected test these bytes belong
		// to): refuse to persist it.
		if f.endpoint == endpoint || (expected != "" && expected == keyHash) {
			return authFailureMessage(f, endpoint)
		}
	}
	return ""
}

// activationBlockMessage refuses to activate a profile whose stored key was
// confirmed rejected (401/403) and has not changed since. The identity
// comparison against the live key is what lets an edit that replaces the key
// clear the block implicitly.
func (h *Handler) activationBlockMessage(profileID, maskedOverride, endpointOverride string) string {
	id := strings.TrimSpace(profileID)
	if id == "" || h.providers == nil {
		return ""
	}
	resolved, ok := h.providers.GetResolved(id)
	if !ok {
		return ""
	}
	h.mu.RLock()
	f, has := h.authFailures[id]
	h.mu.RUnlock()
	if !has {
		return ""
	}
	if f.keyHash != keyFingerprint(resolved.APIKey) {
		return ""
	}
	endpoint := strings.TrimSpace(resolved.EndpointURL)
	if endpointOverride != "" {
		endpoint = strings.TrimSpace(endpointOverride)
	}
	if f.endpoint != "" && endpoint != f.endpoint {
		// The endpoint changed since the failure was recorded; let the user
		// try (the probe or the first handshake will record a fresh result).
		return ""
	}
	msg := authFailureMessage(f, endpoint)
	if masked := strings.TrimSpace(maskedOverride); masked != "" {
		msg += "（当前密钥 " + masked + "）"
	}
	return msg
}

func (h *Handler) cloudManagerURLForTest() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if strings.TrimSpace(h.cloudManagerURL) != "" {
		return h.cloudManagerURL
	}
	return DefaultCloudManagerURL
}

func (h *Handler) profileIDByKey(pm *config.ProviderManager, key string) string {
	if pm == nil || strings.TrimSpace(key) == "" {
		return ""
	}
	_, views := pm.ListViews()
	for _, v := range views {
		if v.IsCloud || v.ReadOnly {
			continue
		}
		resolved, ok := pm.GetResolved(v.ID)
		if ok && strings.TrimSpace(resolved.APIKey) == strings.TrimSpace(key) {
			return v.ID
		}
	}
	return ""
}

func (h *Handler) probeHTTPClient() *http.Client {
	client := &http.Client{Timeout: 8 * time.Second}
	if h.opts.CloudHTTPTransport != nil {
		client.Transport = h.opts.CloudHTTPTransport
	}
	return client
}

func (h *Handler) probeCloud(ctx context.Context, managerURL string) ProviderTestResult {
	target := strings.TrimRight(strings.TrimSpace(managerURL), "/") + "/user/pub-config"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return ProviderTestResult{OK: false, Message: "云端地址无效：" + err.Error()}
	}
	start := time.Now()
	resp, err := h.probeHTTPClient().Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return ProviderTestResult{OK: false, LatencyMS: latency, Message: "无法连接云端服务：" + err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ProviderTestResult{
			OK:         false,
			LatencyMS:  latency,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("云端服务返回异常状态（HTTP %d）", resp.StatusCode),
		}
	}

	var env struct {
		Code int `json:"code"`
		Data struct {
			Version string `json:"version"`
			Name    string `json:"name"`
		} `json:"data"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env)
	msg := fmt.Sprintf("云端服务连通正常（HTTP %d）", resp.StatusCode)
	if env.Data.Version != "" {
		msg = fmt.Sprintf("云端服务连通正常 · 版本 %s", env.Data.Version)
	}
	return ProviderTestResult{
		OK:         true,
		LatencyMS:  latency,
		StatusCode: resp.StatusCode,
		Version:    env.Data.Version,
		Message:    msg,
	}
}

func (h *Handler) probeRealtime(ctx context.Context, p config.ProviderProfile) ProviderTestResult {
	dialer := websocket.DefaultDialer
	if h.opts.SessionOptions.Dialer != nil {
		dialer = h.opts.SessionOptions.Dialer
	} else if h.opts.CloudWSDialer != nil {
		dialer = h.opts.CloudWSDialer
	}
	dialerCopy := *dialer
	dialerCopy.HandshakeTimeout = 7 * time.Second

	targetURL := omni.ResolveUpstreamURL(p.EndpointURL, p.Model)
	dialect := omni.DetectDialect(targetURL, p.Model, p.Dialect)

	header := http.Header{}
	if key := strings.TrimSpace(p.APIKey); key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	if dialect == omni.DialectOpenAI {
		header.Set("OpenAI-Beta", "realtime=v1")
	}
	for k, v := range p.ExtraHeaders {
		if kt := strings.TrimSpace(k); kt != "" {
			header.Set(kt, strings.TrimSpace(v))
		}
	}

	start := time.Now()
	conn, resp, err := dialerCopy.DialContext(ctx, targetURL, header)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		status := 0
		detail := err.Error()
		if resp != nil {
			status = resp.StatusCode
			if resp.Body != nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
				_ = resp.Body.Close()
				if s := strings.TrimSpace(string(raw)); s != "" {
					detail = s
				}
			}
		}
		if p.APIKey != "" {
			detail = strings.ReplaceAll(detail, p.APIKey, "[redacted]")
		}
		return ProviderTestResult{
			OK:         false,
			LatencyMS:  latency,
			StatusCode: status,
			Message:    friendlyRealtimeProbeError(status, detail),
		}
	}
	defer conn.Close()

	// Wait briefly for the server's initial session.created or error event.
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, raw, rErr := conn.ReadMessage()
	latency = time.Since(start).Milliseconds()
	if rErr != nil {
		return ProviderTestResult{
			OK:        false,
			LatencyMS: latency,
			Message:   "WebSocket 已握手，但未收到服务端初始化事件：" + rErr.Error(),
		}
	}
	var ev struct {
		Type  string `json:"type"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &ev) == nil && ev.Type == "error" && ev.Error != nil {
		msg := strings.TrimSpace(ev.Error.Message)
		if msg == "" {
			msg = ev.Error.Code
		}
		return ProviderTestResult{
			OK:        false,
			LatencyMS: latency,
			Message:   "服务端拒绝连接：" + msg,
		}
	}
	return ProviderTestResult{
		OK:        true,
		LatencyMS: latency,
		Message:   fmt.Sprintf("实时语音握手成功（%s）", dialect),
	}
}

func friendlyRealtimeProbeError(status int, detail string) string {
	switch status {
	case http.StatusUnauthorized:
		return "鉴权失败（401），请检查 API Key 是否有效"
	case http.StatusForbidden:
		return "权限不足（403），请确认账号已开通 Realtime 接口权限"
	case http.StatusNotFound:
		return "接口或模型不存在（404），请检查 WebSocket 地址与模型名"
	default:
		if status > 0 {
			return fmt.Sprintf("连接失败（HTTP %d）：%s", status, truncateUTF8(detail, 140))
		}
		return "无法连接实时语音服务：" + truncateUTF8(detail, 140)
	}
}

func (h *Handler) probeChatOpenAI(ctx context.Context, p config.ProviderProfile) ProviderTestResult {
	client := openaichat.Client{
		BaseURL:      p.EndpointURL,
		APIKey:       p.APIKey,
		Model:        p.Model,
		ExtraHeaders: p.ExtraHeaders,
		HTTPClient:   h.probeHTTPClient(),
	}
	start := time.Now()
	res, err := client.Probe(ctx)
	if err != nil {
		latency := time.Since(start).Milliseconds()
		status := 0
		var apiErr *openaichat.APIError
		if errors.As(err, &apiErr) {
			status = apiErr.StatusCode
		}
		msg := err.Error()
		switch status {
		case http.StatusUnauthorized:
			msg = "API Key 无效或未授权（401）"
		case http.StatusForbidden:
			msg = "接口拒绝访问（403），请检查密钥权限或余额"
		case http.StatusNotFound:
			msg = "接口路径或模型不存在（404），请检查 Base URL（通常以 /v1 结尾）"
		case http.StatusTooManyRequests:
			msg = "触发限流或额度不足（429）"
		}
		return ProviderTestResult{
			OK:         false,
			LatencyMS:  latency,
			StatusCode: status,
			Message:    msg,
		}
	}
	msg := "连接成功"
	if len(res.Models) > 0 {
		msg = fmt.Sprintf("连接成功 · 发现 %d 个可用模型", len(res.Models))
	}
	return ProviderTestResult{
		OK:        true,
		LatencyMS: res.LatencyMS,
		Models:    res.Models,
		Message:   msg,
	}
}
