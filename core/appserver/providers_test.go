package appserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

type stubRoundTripper func(*http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProvidersAPIAndHotSwitch(t *testing.T) {
	dir := t.TempDir()
	secrets := config.NewMemorySecretStore()
	mgr, err := config.NewProviderManager(config.ProviderManagerOptions{
		ProvidersPath:          filepath.Join(dir, "providers.json"),
		LegacyConfigPath:       filepath.Join(dir, "missing-config.json"),
		Secrets:                secrets,
		DefaultCloudManagerURL: "https://cloud.example.com/xiaozhi",
		DefaultCloudWSURL:      "wss://cloud.example.com/xiaozhi/v1",
	})
	if err != nil {
		t.Fatalf("NewProviderManager: %v", err)
	}

	var mu sync.Mutex
	var events []BackendChangedEvent

	h, err := NewHandler(Options{
		ProviderManager: mgr,
		SystemToken:     "tok-test",
		BackendMode:     BackendModeAuto,
		CloudHTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/user/pub-config"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"version":"2.5.0","name":"Amadeus"}}`)),
				}, nil
			case strings.HasSuffix(r.URL.Path, "/models"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"deepseek-chat"},{"id":"deepseek-reasoner"}]}`)),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("not found")),
				}, nil
			}
		}),
		OnBackendChanged: func(ev BackendChangedEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	// Default starts on builtin cloud_official.
	if h.ActiveBackendMode() != BackendModeCloud {
		t.Fatalf("initial activeMode = %q, want cloud", h.ActiveBackendMode())
	}

	doJSON := func(method, path string, body any, token string) (*httptest.ResponseRecorder, map[string]any) {
		var rBody io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rBody = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rBody)
		if token != "" {
			req.Header.Set("X-Amadeus-Token", token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var parsed map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
		return rec, parsed
	}

	// Mutating without token must fail with 401.
	rec, _ := doJSON(http.MethodPost, "/api/system/providers/activate", map[string]any{"id": config.BuiltinCloudOfficialID}, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// GET /api/system/providers lists builtin + 3 local model presets.
	rec, body := doJSON(http.MethodGet, "/api/system/providers", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET providers status=%d body=%s", rec.Code, rec.Body.String())
	}
	data := body["data"].(map[string]any)
	if data["activeId"] != config.BuiltinCloudOfficialID {
		t.Fatalf("activeId = %v", data["activeId"])
	}
	if presets, ok := data["presets"].([]any); !ok || len(presets) != 3 {
		t.Fatalf("expected 3 local presets, got %v", data["presets"])
	}

	// Obsolete cloud_custom kind must be rejected with 400.
	rec, _ = doJSON(http.MethodPut, "/api/system/providers", map[string]any{
		"name":       "自建云端",
		"kind":       "cloud_custom",
		"managerURL": "https://example.com/xiaozhi",
		"wsURL":      "wss://example.com/xiaozhi/v1",
	}, "tok-test")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for obsolete cloud_custom, got %d", rec.Code)
	}

	// Test connectivity for a draft DeepSeek chat_openai profile.
	rec, body = doJSON(http.MethodPost, "/api/system/providers/test", map[string]any{
		"name":        "DeepSeek",
		"kind":        "chat_openai",
		"endpointURL": "https://api.deepseek.com/v1",
		"model":       "deepseek-chat",
		"apiKey":      "sk-deepseek-key-9876",
	}, "tok-test")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test status=%d body=%s", rec.Code, rec.Body.String())
	}
	testRes := body["data"].(map[string]any)
	if testRes["ok"] != true {
		t.Fatalf("expected test ok=true, got %+v", testRes)
	}
	models := testRes["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("expected 2 models from probe, got %v", models)
	}

	// PUT /api/system/providers with activate=true creates and hot-switches to local mode!
	rec, body = doJSON(http.MethodPut, "/api/system/providers", map[string]any{
		"name":        "DeepSeek",
		"kind":        "chat_openai",
		"endpointURL": "https://api.deepseek.com/v1",
		"model":       "deepseek-chat",
		"apiKey":      "sk-deepseek-key-9876",
		"ttsMode":     "off",
		"activate":    true,
	}, "tok-test")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT providers status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-deepseek-key-9876") {
		t.Fatalf("API response leaked plaintext API key!")
	}
	if h.ActiveBackendMode() != BackendModeLocal {
		t.Fatalf("after activating chat_openai, activeMode = %q, want local", h.ActiveBackendMode())
	}
	putData := body["data"].(map[string]any)
	createdID := putData["profile"].(map[string]any)["id"].(string)

	// Switch back to cloud_official via POST /api/system/providers/activate.
	rec, _ = doJSON(http.MethodPost, "/api/system/providers/activate", map[string]any{
		"id": config.BuiltinCloudOfficialID,
	}, "tok-test")
	if rec.Code != http.StatusOK {
		t.Fatalf("activate cloud status=%d body=%s", rec.Code, rec.Body.String())
	}
	if h.ActiveBackendMode() != BackendModeCloud {
		t.Fatalf("after switching back to cloud, activeMode = %q, want cloud", h.ActiveBackendMode())
	}

	mu.Lock()
	evCount := len(events)
	mu.Unlock()
	if evCount != 2 {
		t.Fatalf("expected 2 backend.changed callbacks, got %d", evCount)
	}

	// Test probing cloud_official.
	rec, body = doJSON(http.MethodPost, "/api/system/providers/test", map[string]any{
		"id": config.BuiltinCloudOfficialID,
	}, "tok-test")
	if rec.Code != http.StatusOK || body["data"].(map[string]any)["ok"] != true {
		t.Fatalf("cloud probe failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Delete custom profile.
	rec, _ = doJSON(http.MethodDelete, "/api/system/providers/"+createdID, nil, "tok-test")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE provider status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestProvidersAPIQwenAPIKeyOnly(t *testing.T) {
	dir := t.TempDir()
	mgr, err := config.NewProviderManager(config.ProviderManagerOptions{
		ProvidersPath:    filepath.Join(dir, "providers.json"),
		LegacyConfigPath: filepath.Join(dir, "missing-config.json"),
		Secrets:          config.NewMemorySecretStore(),
	})
	if err != nil {
		t.Fatalf("NewProviderManager: %v", err)
	}

	h, err := NewHandler(Options{
		ProviderManager: mgr,
		SystemToken:     "tok-test",
		BackendMode:     BackendModeAuto,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	doJSON := func(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("X-Amadeus-Token", "tok-test")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var parsed map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
		return rec, parsed
	}

	// PUT /api/system/providers with only kind=realtime_qwen + apiKey + activate=true.
	rec, body := doJSON(http.MethodPut, "/api/system/providers", map[string]any{
		"kind":     "realtime_qwen",
		"apiKey":   "sk-qwen-test-key-1234",
		"activate": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT qwen key-only status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-qwen-test-key-1234") {
		t.Fatalf("API response leaked plaintext API key")
	}
	if h.ActiveBackendMode() != BackendModeLocal {
		t.Fatalf("ActiveBackendMode = %q, want %q", h.ActiveBackendMode(), BackendModeLocal)
	}
	data := body["data"].(map[string]any)
	profile := data["profile"].(map[string]any)
	if profile["endpointURL"] != config.RealtimeURL {
		t.Fatalf("profile.endpointURL = %v, want %q", profile["endpointURL"], config.RealtimeURL)
	}
	if profile["model"] != config.RealtimeModel {
		t.Fatalf("profile.model = %v, want %q", profile["model"], config.RealtimeModel)
	}
	if profile["ttsMode"] != string(config.TTSModeQwen) {
		t.Fatalf("profile.ttsMode = %v, want %q", profile["ttsMode"], config.TTSModeQwen)
	}
	if profile["hasApiKey"] != true {
		t.Fatalf("profile.hasApiKey = %v, want true", profile["hasApiKey"])
	}

	// POST /api/system/providers/test with only kind=realtime_qwen + apiKey must pass
	// validation (defaults applied) and reach the network dialer instead of failing validation.
	rec, body = doJSON(http.MethodPost, "/api/system/providers/test", map[string]any{
		"kind":   "realtime_qwen",
		"apiKey": "sk-qwen-test-key-1234",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test qwen key-only status=%d body=%s", rec.Code, rec.Body.String())
	}
	testRes := body["data"].(map[string]any)
	if testRes["ok"] != false {
		t.Fatalf("expected ok=false against dummy key, got %+v", testRes)
	}
	msg, _ := testRes["message"].(string)
	if strings.Contains(msg, "地址无效") || strings.Contains(msg, "请填写") {
		t.Fatalf("expected defaults to pass validation, got validation error: %q", msg)
	}

	// Local WS server verifying qwen dialect probe succeeds when only kind + apiKey + local ws endpoint are provided.
	var gotAuth string
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		conn, uErr := upgrader.Upgrade(w, r, nil)
		if uErr != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteJSON(map[string]any{"type": "session.created"})
	}))
	defer wsSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http") + "/api-ws/v1/realtime"
	rec, body = doJSON(http.MethodPost, "/api/system/providers/test", map[string]any{
		"kind":        "realtime_qwen",
		"apiKey":      "sk-qwen-test-key-1234",
		"endpointURL": wsURL,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test local qwen ws status=%d body=%s", rec.Code, rec.Body.String())
	}
	localRes := body["data"].(map[string]any)
	if localRes["ok"] != true {
		t.Fatalf("expected ok=true against local WS server, got %+v", localRes)
	}
	if gotAuth != "Bearer sk-qwen-test-key-1234" {
		t.Fatalf("ws Authorization header = %q, want Bearer sk-qwen-test-key-1234", gotAuth)
	}
}
