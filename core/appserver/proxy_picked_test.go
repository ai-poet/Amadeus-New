package appserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
)

func TestPickedStoreAuthStreamAndExpiry(t *testing.T) {
	h, err := NewHandler(Options{
		BackendMode: BackendModeCloud,
		SystemToken: "secret-tok",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()

	// Register in-memory image.
	imgInfo, err := h.Picked().Register(PickedEntry{
		Name: "avatar.png",
		MIME: "image/png",
		Data: []byte("PNGDATA"),
	})
	if err != nil || !strings.HasPrefix(imgInfo.URL, "/api/system/picked/") {
		t.Fatalf("Register image failed: %+v err=%v", imgInfo, err)
	}

	// Missing token -> 401.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, imgInfo.URL, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d, want 401", rec.Code)
	}

	// Valid token -> 200 with bytes and MIME.
	req := httptest.NewRequest(http.MethodGet, imgInfo.URL, nil)
	req.Header.Set("X-Amadeus-Token", "secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "PNGDATA" || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("picked image = %d ct=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	// Register temporary file on disk (streaming audio).
	tmpFile := filepath.Join(t.TempDir(), "track.mp3")
	if err := os.WriteFile(tmpFile, []byte("MP3STREAM"), 0600); err != nil {
		t.Fatal(err)
	}
	audInfo, err := h.Picked().Register(PickedEntry{
		Name:      "track.mp3",
		Path:      tmpFile,
		Temporary: true,
	})
	if err != nil || audInfo.MIME != "audio/mpeg" || audInfo.Size != 9 {
		t.Fatalf("Register audio = %+v err=%v", audInfo, err)
	}
	req = httptest.NewRequest(http.MethodGet, audInfo.URL, nil)
	req.Header.Set("X-Amadeus-Token", "secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "MP3STREAM" {
		t.Fatalf("picked audio = %d body=%q", rec.Code, rec.Body.String())
	}

	// Advance clock past TTL -> expired and temporary file deleted.
	h.Picked().now = func() time.Time { return time.Now().Add(pickedFileTTL + time.Minute) }
	req = httptest.NewRequest(http.MethodGet, audInfo.URL, nil)
	req.Header.Set("X-Amadeus-Token", "secret-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expired picked file = %d, want 404", rec.Code)
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatalf("temporary file should be deleted after expiry, stat err=%v", err)
	}
}

func TestBackendModeAutoAndCloudHTTPProxy(t *testing.T) {
	// Fake cloud API using an in-memory RoundTripper (runs without TCP sockets inside sandbox).
	var gotPath, gotQuery, gotAuth, gotOrigin string
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotPath = req.URL.Path
		gotQuery = req.URL.RawQuery
		gotAuth = req.Header.Get("Authorization")
		gotOrigin = req.Header.Get("Origin")
		body := `{"code":0,"msg":"","data":{"from":"cloud"}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	// Missing local config in "auto" mode -> resolves to "cloud" and omits AutoLoginScript.
	missingCfg := filepath.Join(t.TempDir(), "does-not-exist.json")
	h, err := NewHandler(Options{
		ConfigProvider:     config.LocalConfigProvider{Path: missingCfg},
		WebFS:              fstest.MapFS{"index.html": {Data: []byte("<html><head></head><body>ok</body></html>")}},
		BackendMode:        BackendModeAuto,
		CloudManagerURL:    "https://cloud.example/xiaozhi",
		CloudWSURL:         "wss://ws.cloud.example/xiaozhi/v1",
		CloudHTTPTransport: rt,
		SystemToken:        "tok123",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()

	if h.ActiveBackendMode() != BackendModeCloud {
		t.Fatalf("auto without config should resolve to cloud, got %q", h.ActiveBackendMode())
	}

	// index.html in cloud mode must NOT inject fake AutoLoginScript.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(rec.Body.String(), "CapacitorStorage.token") {
		t.Fatalf("cloud mode index.html must not inject AutoLoginScript: %s", rec.Body.String())
	}

	// /xiaozhi/user/info forwards to cloudManagerURL with Authorization preserved and loopback Origin stripped.
	req := httptest.NewRequest(http.MethodGet, "/xiaozhi/user/info?foo=bar", nil)
	req.Header.Set("Authorization", "Bearer real-token")
	req.Header.Set("Origin", "http://127.0.0.1:39200")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"from":"cloud"`) {
		t.Fatalf("cloud proxy response = %d %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/xiaozhi/user/info" || gotQuery != "foo=bar" || gotAuth != "Bearer real-token" || gotOrigin != "" {
		t.Fatalf("proxied request mismatch: path=%q query=%q auth=%q origin=%q", gotPath, gotQuery, gotAuth, gotOrigin)
	}

	// GET /api/system/backend returns cloud info.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/system/backend", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"cloud"`) {
		t.Fatalf("GET /api/system/backend = %d %s", rec.Code, rec.Body.String())
	}

	// PUT /api/system/backend without token -> 401.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/system/backend", strings.NewReader(`{"mode":"local"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT backend without token = %d, want 401", rec.Code)
	}

	// PUT /api/system/backend with token -> switches to local.
	putReq := httptest.NewRequest(http.MethodPut, "/api/system/backend", bytes.NewBufferString(`{"mode":"local"}`))
	putReq.Header.Set("X-Amadeus-Token", "tok123")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, putReq)
	if rec.Code != http.StatusOK || h.ActiveBackendMode() != BackendModeLocal {
		t.Fatalf("PUT backend to local = %d mode=%q body=%s", rec.Code, h.ActiveBackendMode(), rec.Body.String())
	}

	// In local mode, index.html injects AutoLoginScript.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), "CapacitorStorage.token") {
		t.Fatalf("local mode index.html should inject AutoLoginScript")
	}

	// Auto mode WITH valid config resolves to local.
	validCfg := writeTestConfig(t)
	hLocal, err := NewHandler(Options{
		ConfigProvider: config.LocalConfigProvider{Path: validCfg},
		BackendMode:    BackendModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hLocal.CloseAll()
	if hLocal.ActiveBackendMode() != BackendModeLocal {
		t.Fatalf("auto with valid config should resolve to local, got %q", hLocal.ActiveBackendMode())
	}
}

func TestCloudWSProxyBidirectional(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var upstreamQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamQuery = r.URL.RawQuery
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mt, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.TextMessage {
				var m map[string]any
				_ = json.Unmarshal(msg, &m)
				m["echo"] = true
				out, _ := json.Marshal(m)
				_ = conn.WriteMessage(websocket.TextMessage, out)
			} else {
				_ = conn.WriteMessage(mt, append([]byte("BIN:"), msg...))
			}
		}
	}))
	defer upstream.Close()

	wsURL := "ws" + strings.TrimPrefix(upstream.URL, "http") + "/xiaozhi/v1"
	h, err := NewHandler(Options{
		BackendMode: BackendModeCloud,
		CloudWSURL:  wsURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()

	localSrv := httptest.NewServer(h)
	defer localSrv.Close()

	clientWSURL := "ws" + strings.TrimPrefix(localSrv.URL, "http") + "/xiaozhi/v1?device-id=dev1&token=abc"
	conn, _, err := websocket.DefaultDialer.Dial(clientWSURL, nil)
	if err != nil {
		t.Fatalf("dial local ws proxy: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello"}`)); err != nil {
		t.Fatal(err)
	}
	mt, payload, err := conn.ReadMessage()
	if err != nil || mt != websocket.TextMessage || !strings.Contains(string(payload), `"echo":true`) {
		t.Fatalf("text proxy mismatch: mt=%d payload=%q err=%v", mt, payload, err)
	}

	if err := conn.WriteMessage(websocket.BinaryMessage, []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	mt, payload, err = conn.ReadMessage()
	if err != nil || mt != websocket.BinaryMessage || string(payload) != "BIN:\x01\x02\x03" {
		t.Fatalf("binary proxy mismatch: mt=%d payload=%q err=%v", mt, payload, err)
	}

	if !strings.Contains(upstreamQuery, "device-id=dev1") || !strings.Contains(upstreamQuery, "token=abc") {
		t.Fatalf("upstream query missing params: %q", upstreamQuery)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
