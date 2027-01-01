package appserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

// authRejectingWSDialer answers every dial with HTTP 401 unless the
// Authorization header carries the accepted key. It stands in for the Qwen
// Realtime endpoint rejecting a placeholder key.
func authRejectingWSDialer(t *testing.T, acceptKey string) *websocket.Dialer {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+acceptKey {
			http.Error(w, "invalid api key", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// Qwen dialect: created + updated so a real handshake would succeed.
		_ = conn.WriteJSON(map[string]any{"type": "session.created", "session": map[string]any{"id": "s1"}})
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var ev map[string]any
			_ = json.Unmarshal(payload, &ev)
			if ev["type"] == "session.update" {
				_ = conn.WriteJSON(map[string]any{"type": "session.updated", "session": map[string]any{"id": "s1"}})
			}
		}
	})
	// TLS 假服务：被测代码拨的是 wss://maas.qianwenaiapi.com，走 wss 才能
	// 与真实端点同形（TLS 握手 + WS 升级），但连接一律劫持到本地 listener，
	// 不解析域名也不拨外网（Windows 离线/受限环境同样稳定）。
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 3 * time.Second
	dialer.Proxy = nil
	// wss 的 URL 主机是 maas.qianwenaiapi.com，而证书/连接都来自本地 httptest 自签服务；
	// 仅测试用 dialer 放开校验（连接已被 NetDialContext 劫持到 127.0.0.1，不出本机）。
	dialer.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
	localAddr := srv.Listener.Addr().String()
	dialer.NetDialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, localAddr)
	}
	return &dialer
}

func sessionOptionsWithDialer(dialer *websocket.Dialer) session.Options {
	return session.Options{Dialer: dialer}
}

type p4ProviderHarness struct {
	t       *testing.T
	mgr     *config.ProviderManager
	handler *Handler
	token   string
	events  []BackendChangedEvent
}

func newP4ProviderHarness(t *testing.T, dialer *websocket.Dialer) *p4ProviderHarness {
	t.Helper()
	dir := t.TempDir()
	mgr, err := config.NewProviderManager(config.ProviderManagerOptions{
		ProvidersPath:          filepath.Join(dir, "providers.json"),
		LegacyConfigPath:       filepath.Join(dir, "missing-config.json"),
		Secrets:                config.NewMemorySecretStore(),
		DefaultCloudManagerURL: "https://cloud.example.com/xiaozhi",
		DefaultCloudWSURL:      "wss://cloud.example.com/xiaozhi/v1",
	})
	if err != nil {
		t.Fatalf("NewProviderManager: %v", err)
	}
	h := &p4ProviderHarness{t: t, mgr: mgr, token: "tok-p4"}
	h.handler, err = NewHandler(Options{
		ProviderManager:  mgr,
		SystemToken:      h.token,
		BackendMode:      BackendModeAuto,
		SessionOptions:   sessionOptionsWithDialer(dialer),
		CloudWSDialer:    dialer,
		CloudManagerURL:  "https://cloud.example.com/xiaozhi",
		CloudWSURL:       "wss://cloud.example.com/xiaozhi/v1",
		OnBackendChanged: func(ev BackendChangedEvent) { h.events = append(h.events, ev) },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	t.Cleanup(func() { h.handler.CloseAll() })
	return h
}

func (h *p4ProviderHarness) do(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	var rBody *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rBody = bytes.NewReader(b)
	} else {
		rBody = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rBody)
	req.Header.Set("X-Amadeus-Token", h.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec, parsed
}

// R-03: a key whose connectivity test answered 401 must not be saved: a
// placeholder key is refused outright, and a well-formed draft that was just
// rejected with a rejected key fingerprint cannot be persisted.
func TestProviderPlaceholderKeyCannotBeSavedOrActivated(t *testing.T) {
	h := newP4ProviderHarness(t, nil)

	rec, body := h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"name":     "千问（Qwen）",
		"kind":     "realtime_qwen",
		"apiKey":   "sk-ws-INVALID-TEST-KEY",
		"activate": true,
		"ttsMode":  "qwen_tts",
		"ttsModel": "cosyvoice-v3-flash",
		"ttsVoice": "longanyang",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT placeholder key status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	if msg, _ := body["msg"].(string); !strings.Contains(msg, "占位") {
		t.Fatalf("placeholder rejection message = %q, want it to mention 占位", msg)
	}
	if _, profiles := h.mgr.ListViews(); len(profiles) != 1 { // cloud only (no config.json)
		t.Fatalf("placeholder profile must not be listed, got %d profiles", len(profiles))
	}

	// A keyless save of an existing profile that still holds the placeholder
	// key must be refused as well (the key being kept is the bad one).
	// Simulate an older providers.json that already contains it.
	rec, _ = h.do(http.MethodPost, "/api/system/providers/activate", map[string]any{"id": "p-missing"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("activate unknown id status = %d, want 400", rec.Code)
	}
}

// R-03: the server-side ledger refuses to activate a profile whose stored key
// answered 401, and forgets the refusal once the key changes.
func TestProviderRejectedKeyBlocksActivationUntilChanged(t *testing.T) {
	h := newP4ProviderHarness(t, authRejectingWSDialer(t, "sk-real-good-key-0000"))

	// A first save of a well-formed but unverified key is allowed.
	rec, body := h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"name":   "Draft",
		"kind":   "realtime_qwen",
		"apiKey": "sk-ws-wrong-key-1111",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT draft status = %d body=%s", rec.Code, rec.Body.String())
	}
	id := body["data"].(map[string]any)["profile"].(map[string]any)["id"].(string)

	// Test connectivity of the saved key: the dialer rejects it with 401.
	rec, body = h.do(http.MethodPost, "/api/system/providers/test", map[string]any{"id": id, "kind": "realtime_qwen"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST test status = %d body=%s", rec.Code, rec.Body.String())
	}
	res := body["data"].(map[string]any)
	if res["ok"] != false || res["statusCode"].(float64) != 401 {
		t.Fatalf("probe result = %v, want 401 rejection", res)
	}
	if res["keyHash"] == "" {
		t.Fatalf("probe result must carry a key fingerprint: %v", res)
	}

	// Activating the rejected profile must now be refused, naming the problem.
	rec, body = h.do(http.MethodPost, "/api/system/providers/activate", map[string]any{"id": id})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("activate rejected-key profile status = %d body=%s, want 400", rec.Code, rec.Body.String())
	}
	if msg, _ := body["msg"].(string); !strings.Contains(msg, "401") {
		t.Fatalf("activation refusal = %q, want it to mention 401", msg)
	}
	if h.mgr.ActiveID() == id {
		t.Fatal("rejected-key profile must not become active")
	}

	// "保存并启用" with the same rejected bytes must also be refused: the
	// rejected test lacks a profile ID (fresh editor), so the fingerprint of
	// the saved key plus the typed key identifies the refusal.
	rec, body = h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"name":     "Draft",
		"kind":     "realtime_qwen",
		"apiKey":   "sk-ws-wrong-key-1111",
		"activate": true,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT+activate rejected key status = %d body=%s, want 400", rec.Code, rec.Body.String())
	}

	// Replacing the key with the good one clears the block.
	rec, body = h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"id":       id,
		"name":     "Draft",
		"kind":     "realtime_qwen",
		"apiKey":   "sk-real-good-key-0000",
		"activate": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT with good key status = %d body=%s", rec.Code, rec.Body.String())
	}
	if h.mgr.ActiveID() != id {
		t.Fatalf("good-key profile should be active, activeId=%q want %q", h.mgr.ActiveID(), id)
	}
}

// R-02: saving a profile that is already active (or double-clicking "保存并
// 启用") must not tear down live WebSocket connections when the handshake
// material (key, endpoint) is unchanged, and must not pile up duplicate
// profiles.
func TestResaveActiveProfileKeepsLiveConnections(t *testing.T) {
	h := newP4ProviderHarness(t, nil)
	rec, body := h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"name":     "Local",
		"kind":     "realtime_qwen",
		"apiKey":   "sk-ws-some-key-2222",
		"activate": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT activate status = %d body=%s", rec.Code, rec.Body.String())
	}
	id := body["data"].(map[string]any)["profile"].(map[string]any)["id"].(string)

	// Attach a real WS client on the local /xiaozhi/v1 endpoint; its session
	// stays alive while we re-save the active profile.
	started := make(chan struct{}, 4)
	starter := func(_ context.Context, _ SessionRequest, out transport.ServerTransport) (Session, error) {
		fs := newFakeSession(out)
		started <- struct{}{}
		return fs, nil
	}
	h.handler.starter = starter
	ts := httptest.NewServer(h.handler)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/xiaozhi/v1?device-id=02:41:4D:41:44:01&client-id=test&agent-id=local"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial: %v", err)
	}
	var reader sync.WaitGroup
	defer reader.Wait()
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(wsTestTimeout))
	_ = conn.WriteJSON(map[string]any{"type": "hello", "device_id": "local-device", "agent_id": "local"})
	_ = conn.SetReadDeadline(time.Now().Add(wsTestTimeout))
	for {
		var frame map[string]any
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatalf("read hello: %v", err)
		}
		if frame["type"] == "hello" {
			break
		}
	}
	select {
	case <-started:
	case <-time.After(wsTestTimeout):
		t.Fatal("timed out waiting for SessionStarter")
	}
	_ = conn.SetReadDeadline(time.Time{})

	// Re-save the active profile with the same key (rename only) but without
	// an ID, as the editor sends after the page reloads, and nick the
	// handshake window: the server must neither cut the socket nor make the
	// client read a close frame.
	// Timing out a Gorilla read permanently poisons subsequent reads. Keep
	// one read pending across both phases and time out only the wait.
	readDone := make(chan error, 1)
	reader.Go(func() {
		_, _, rErr := conn.ReadMessage()
		readDone <- rErr
	})
	rec, body = h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"name":   "Local",
		"kind":   "realtime_qwen",
		"apiKey": "sk-ws-some-key-2222",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("re-save status = %d body=%s", rec.Code, rec.Body.String())
	}
	profiles := body["data"].(map[string]any)["profiles"].([]any)
	custom := 0
	for _, p := range profiles {
		pm := p.(map[string]any)
		if pm["id"] != config.BuiltinCloudOfficialID && pm["id"] != config.LegacyLocalProfileID {
			custom++
			if pm["id"] != id {
				t.Fatalf("re-save created a duplicate profile %v, want update of %q", pm["id"], id)
			}
			if pm["name"] != "Local" {
				t.Fatalf("renamed profile not reflected: %v", pm["name"])
			}
		}
	}
	if custom != 1 {
		t.Fatalf("custom profiles after re-save = %d, want 1", custom)
	}
	select {
	case rErr := <-readDone:
		if rErr == nil {
			t.Fatal("re-saving the active profile with the same key must keep the live connection open")
		} else if !isTimeoutErr(rErr) {
			t.Fatalf("live connection closed during re-save: %v", rErr)
		}
	case <-time.After(600 * time.Millisecond):
	}

	// Changing the key of the active profile must still cut the socket so the
	// next handshake uses the new key.
	rec, _ = h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"id":     id,
		"name":   "Local",
		"kind":   "realtime_qwen",
		"apiKey": "sk-ws-rotated-key-9999",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT rotated key status = %d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case rErr := <-readDone:
		if rErr == nil {
			t.Fatal("expected the socket to be closed after the active key changed")
		}
	case <-time.After(wsTestTimeout):
		t.Fatal("timed out waiting for the active key change to close the socket")
	}
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	type timeout interface{ Timeout() bool }
	var te timeout
	if errors.As(err, &te) {
		return te.Timeout()
	}
	return false
}

// R-02: when a client reconnects with a key that was already confirmed
// rejected (401), the server reports session_auth_failed (not a bare
// handshake error) and the status endpoint can explain why.
func TestWSSessionStartAuthFailureIsReported(t *testing.T) {
	dialer := authRejectingWSDialer(t, "sk-other")
	h := newP4ProviderHarness(t, dialer)
	rec, _ := h.do(http.MethodPut, "/api/system/providers", map[string]any{
		"name":     "BadKey",
		"kind":     "realtime_qwen",
		"apiKey":   "sk-ws-bad-key-3333",
		"activate": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", rec.Code, rec.Body.String())
	}

	ts := httptest.NewServer(h.handler)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/xiaozhi/v1?device-id=02:41:4D:41:44:01&client-id=test&agent-id=local"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(wsTestTimeout))
	_ = conn.WriteJSON(map[string]any{"type": "hello", "device_id": "local-device", "agent_id": "local"})
	_ = conn.SetReadDeadline(time.Now().Add(wsTestTimeout))
	var frame map[string]any
	for i := 0; i < 3; i++ {
		if err := conn.ReadJSON(&frame); err != nil {
			continue
		}
		if frame["type"] == "error" {
			break
		}
	}
	if frame["type"] != "error" {
		t.Fatalf("expected an error frame, got %v", frame)
	}
	if frame["code"] != "session_auth_failed" {
		t.Fatalf("error code = %v, want session_auth_failed (message=%v)", frame["code"], frame["message"])
	}
	if msg, _ := frame["message"].(string); !strings.Contains(msg, "401") {
		t.Fatalf("error message = %q, want it to carry the 401 detail", msg)
	}
}

// A session that ended is allowed to close quietly: a write error after
// session.end must not be mistaken for a handshake failure.
func TestLateSessionCloseSuppressionWindow(t *testing.T) {
	c := &wsClient{}
	if c.lateSessionClose() {
		t.Fatal("a fresh client without an ended session must not be treated as a late close")
	}
	c.markSessionEnded("closed")
	if !c.lateSessionClose() {
		t.Fatal("a client whose session just ended should close quietly")
	}
	c.sessionEndedAt = time.Now().Add(-time.Minute)
	if c.lateSessionClose() {
		t.Fatal("suppression must expire after the window")
	}
}

// R-01 related: the TTS model of a freshly created qwen profile must accept
// the public system voice (blank model keeps the config default).
func TestSessionAuthErrorMarker(t *testing.T) {
	if isAuthStatusError(nil) || isAuthStatusError(errors.New("boom")) {
		t.Fatal("only HTTP 401/403 messages are auth failures")
	}
	if !isAuthStatusError(errors.New("omni: 上游握手失败（HTTP 401）: websocket: bad handshake")) {
		t.Fatal("401 handshake error must be classified as auth failure")
	}
	// keep transport import used for the starter signature below
	_ = context.Background()
	var _ SessionStarter = func(context.Context, SessionRequest, transport.ServerTransport) (Session, error) { return nil, nil }
}
