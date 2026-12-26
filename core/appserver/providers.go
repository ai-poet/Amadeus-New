package appserver

import (
	"context"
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
}

type providersListResponse struct {
	ActiveID      string                       `json:"activeId"`
	ActiveMode    string                       `json:"activeMode"`
	ActiveProfile *config.ProviderProfileView  `json:"activeProfile,omitempty"`
	Profiles      []config.ProviderProfileView `json:"profiles"`
	Presets       []config.ProviderPreset      `json:"presets"`
}

func (h *Handler) syncFromActiveProfile(emit bool) BackendChangedEvent {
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

	h.configuredMode = nextMode
	h.activeMode = nextMode
	h.activeProfileID = active.ID
	h.activeProfileName = active.Name
	h.activeProfileKind = active.Kind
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

	changed := prevMode != h.activeMode || prevProfileID != h.activeProfileID ||
		prevMgr != h.cloudManagerURL || prevWS != h.cloudWSURL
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

	if emit || changed {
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
		}
		if err := decodeJSONBody(r, &req); err != nil {
			writeSystemError(w, http.StatusBadRequest, "invalid provider payload")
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
		var ev *BackendChangedEvent
		if req.Activate {
			if _, err := h.providers.Activate(view.ID); err != nil {
				writeSystemError(w, http.StatusInternalServerError, err.Error())
				return
			}
			e := h.syncFromActiveProfile(true)
			ev = &e
		} else if wasActive {
			e := h.syncFromActiveProfile(true)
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
	if id := strings.TrimSpace(draft.ID); id != "" && h.providers != nil {
		if stored, ok := h.providers.GetResolved(id); ok {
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
	if draft.Kind == config.ProviderCloudOfficial {
		if strings.TrimSpace(draft.ManagerURL) == "" {
			h.mu.RLock()
			draft.ManagerURL = DefaultCloudManagerURL
			h.mu.RUnlock()
		}
		if strings.TrimSpace(draft.WSURL) == "" {
			draft.WSURL = DefaultCloudWSURL
		}
	}
	if err := draft.Validate(true); err != nil {
		return ProviderTestResult{OK: false, Message: err.Error()}
	}

	ctx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
	defer cancel()

	switch draft.Kind {
	case config.ProviderCloudOfficial:
		return h.probeCloud(ctx, draft.ManagerURL)
	case config.ProviderRealtimeQwen, config.ProviderRealtimeOpenAI:
		return h.probeRealtime(ctx, draft)
	case config.ProviderChatOpenAI:
		return h.probeChatOpenAI(ctx, draft)
	default:
		return ProviderTestResult{OK: false, Message: fmt.Sprintf("不支持的 Provider 类型: %s", draft.Kind)}
	}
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
