package appserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/opus"
	"github.com/ai-poet/amadeus-system-new/core/transport"
	"github.com/ai-poet/amadeus-system-new/web"
)

type fakeSession struct {
	mu    sync.Mutex
	out   transport.ServerTransport
	audio [][]byte
	texts []struct {
		text     string
		textOnly bool
	}
	videoCtrls []string
	images     [][]byte
	interrupts int
	closed     bool
	done       chan struct{}
}

func newFakeSession(out transport.ServerTransport) *fakeSession {
	return &fakeSession{out: out, done: make(chan struct{})}
}

func (f *fakeSession) AppendAudio(pcm []byte) error {
	cp := make([]byte, len(pcm))
	copy(cp, pcm)
	f.mu.Lock()
	f.audio = append(f.audio, cp)
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) SendText(_ context.Context, text string, textOnly bool) error {
	f.mu.Lock()
	f.texts = append(f.texts, struct {
		text     string
		textOnly bool
	}{text: text, textOnly: textOnly})
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) Interrupt() error {
	f.mu.Lock()
	f.interrupts++
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) HandleVideoControl(action string) {
	f.mu.Lock()
	f.videoCtrls = append(f.videoCtrls, action)
	f.mu.Unlock()
}

func (f *fakeSession) AppendImage(jpeg []byte) error {
	cp := make([]byte, len(jpeg))
	copy(cp, jpeg)
	f.mu.Lock()
	f.images = append(f.images, cp)
	f.mu.Unlock()
	return nil
}

func (f *fakeSession) Done() <-chan struct{} { return f.done }
func (f *fakeSession) Err() error            { return nil }
func (f *fakeSession) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.done)
	}
	return nil
}

func writeTestConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	content := `{
		"apiKey": "sk-test-fake",
		"role": {
			"name": "牧濑红莉栖",
			"systemPrompt": "你是助手",
			"userName": "冈部伦太郎"
		}
	}`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func decodeEnvelope(t *testing.T, resp *http.Response, dataDst any) apiEnvelope {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v (body=%s)", err, string(raw))
	}
	if dataDst != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, dataDst); err != nil {
			t.Fatalf("unmarshal data: %v (data=%s)", err, string(env.Data))
		}
	}
	return apiEnvelope{Code: env.Code, Msg: env.Msg, Data: env.Data}
}

func TestHTTPStaticAndEndpoints(t *testing.T) {
	cfgPath := writeTestConfig(t)
	webFS := fstest.MapFS{
		"index.html":            {Data: []byte("<!doctype html><html><head><title>Amadeus</title></head><body>app</body></html>")},
		"assets/app.js":         {Data: []byte("console.log('ok')")},
		"sprites/manifest.json": {Data: []byte(`{"version":1}`)},
	}

	h, err := NewHandler(Options{
		ConfigProvider: config.LocalConfigProvider{Path: cfgPath},
		WebFS:          webFS,
		SessionStarter: func(_ context.Context, _ SessionRequest, out transport.ServerTransport) (Session, error) {
			return newFakeSession(out), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	// Static root + auto-login script injection
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "CapacitorStorage.token") {
		t.Fatalf("GET / status=%d body=%s", resp.StatusCode, string(body))
	}

	// SPA fallback on unknown frontend route
	resp, err = http.Get(ts.URL + "/chat")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<title>Amadeus</title>") {
		t.Fatalf("GET /chat status=%d", resp.StatusCode)
	}

	// Static asset with content-type
	resp, err = http.Get(ts.URL + "/assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") {
		t.Fatalf("GET /assets/app.js status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// Missing asset returns 404, not index.html
	resp, err = http.Get(ts.URL + "/assets/missing.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /assets/missing.js status=%d, want 404", resp.StatusCode)
	}

	// POST /xiaozhi/user/login
	resp, err = http.Post(ts.URL+"/xiaozhi/user/login", "application/json", strings.NewReader(`{"username":"any","password":"any"}`))
	if err != nil {
		t.Fatal(err)
	}
	var login loginResponseDTO
	env := decodeEnvelope(t, resp, &login)
	if env.Code != 0 || login.Token != "local" || login.RefreshToken != "local" || login.UserID != "local" {
		t.Fatalf("login = %+v (env=%+v)", login, env)
	}

	// GET /xiaozhi/user/info
	resp, err = http.Get(ts.URL + "/xiaozhi/user/info")
	if err != nil {
		t.Fatal(err)
	}
	var user userInfoDTO
	env = decodeEnvelope(t, resp, &user)
	if env.Code != 0 || user.ID != "local" || user.Nickname != "冈部伦太郎" {
		t.Fatalf("user/info = %+v", user)
	}

	// GET /xiaozhi/user/pub-config
	resp, err = http.Get(ts.URL + "/xiaozhi/user/pub-config")
	if err != nil {
		t.Fatal(err)
	}
	var pub publicConfigDTO
	env = decodeEnvelope(t, resp, &pub)
	if env.Code != 0 || pub.Version != "local" {
		t.Fatalf("pub-config = %+v", pub)
	}

	// GET /xiaozhi/agent/list
	resp, err = http.Get(ts.URL + "/xiaozhi/agent/list")
	if err != nil {
		t.Fatal(err)
	}
	var agents []agentDTO
	env = decodeEnvelope(t, resp, &agents)
	if env.Code != 0 || len(agents) != 1 || agents[0].ID != "local" || agents[0].AgentName != "牧濑红莉栖" {
		t.Fatalf("agent/list = %+v", agents)
	}

	// GET /xiaozhi/agent/local/sessions & chat-history
	resp, err = http.Get(ts.URL + "/xiaozhi/agent/local/sessions?page=1&limit=20")
	if err != nil {
		t.Fatal(err)
	}
	var sessPage struct {
		Total int   `json:"total"`
		List  []any `json:"list"`
	}
	env = decodeEnvelope(t, resp, &sessPage)
	if env.Code != 0 || sessPage.Total != 0 || len(sessPage.List) != 0 {
		t.Fatalf("sessions = %+v", sessPage)
	}

	resp, err = http.Get(ts.URL + "/xiaozhi/agent/local/chat-history/s1")
	if err != nil {
		t.Fatal(err)
	}
	var hist []any
	env = decodeEnvelope(t, resp, &hist)
	if env.Code != 0 || len(hist) != 0 {
		t.Fatalf("chat-history = %+v", hist)
	}

	// GET /xiaozhi/device/list returns owned device with valid MAC
	resp, err = http.Get(ts.URL + "/xiaozhi/device/list")
	if err != nil {
		t.Fatal(err)
	}
	var devPage struct {
		Total int         `json:"total"`
		List  []deviceDTO `json:"list"`
	}
	env = decodeEnvelope(t, resp, &devPage)
	if env.Code != 0 || devPage.Total != 1 || devPage.List[0].OwnerID != "local" || devPage.List[0].MacAddress != localDeviceMAC {
		t.Fatalf("device/list = %+v", devPage)
	}

	// GET & PUT /xiaozhi/api/skin-config
	resp, err = http.Get(ts.URL + "/xiaozhi/api/skin-config")
	if err != nil {
		t.Fatal(err)
	}
	var skinCfg skinConfigDTO
	env = decodeEnvelope(t, resp, &skinCfg)
	if env.Code != 0 || skinCfg.Effective != "default" || skinCfg.Current != "default" {
		t.Fatalf("skin-config GET = %+v", skinCfg)
	}

	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/xiaozhi/api/skin-config/selection", strings.NewReader(`{"skin":"christmas"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	env = decodeEnvelope(t, resp, &skinCfg)
	if env.Code != 0 || skinCfg.Effective != "christmas" || skinCfg.Selection == nil || *skinCfg.Selection != "christmas" {
		t.Fatalf("skin-config PUT = %+v", skinCfg)
	}
	// Verify skin persisted back into config.json
	reloaded, err := (config.LocalConfigProvider{Path: cfgPath}).GetUserConfigWithContext(t.Context(), config.UserConfigRequest{})
	if err != nil || reloaded.Skin != "christmas" {
		t.Fatalf("reloaded skin=%q err=%v", reloaded.Skin, err)
	}

	// Unknown /xiaozhi/* endpoint returns code 0 data null without erroring
	resp, err = http.Get(ts.URL + "/xiaozhi/some/unimplemented/path")
	if err != nil {
		t.Fatal(err)
	}
	env = decodeEnvelope(t, resp, nil)
	if env.Code != 0 {
		t.Fatalf("unknown endpoint code=%d, want 0", env.Code)
	}
}

func TestWSHandshakeAudioEventsAndControls(t *testing.T) {
	started := make(chan *fakeSession, 1)
	h, err := NewHandler(Options{
		SessionStarter: func(ctx context.Context, req SessionRequest, out transport.ServerTransport) (Session, error) {
			fs := newFakeSession(out)
			select {
			case started <- fs:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return fs, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	ts := httptest.NewServer(h)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/xiaozhi/v1?device-id=02:41:4D:41:44:01&client-id=test&agent-id=local&protocol-version=1"
	socket, _, err := websocket.DefaultDialer.DialContext(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial: %v", err)
	}
	conn := testWSConn{socket}
	defer conn.Close()

	// 1. Hello handshake
	if err := conn.WriteJSON(map[string]any{
		"type":         "hello",
		"device_id":    "02:41:4D:41:44:01",
		"client_type":  "app",
		"transport":    "websocket",
		"version":      1,
		"session_id":   "",
		"agent_id":     "local",
		"listen_mode":  "realtime",
		"features":     map[string]bool{"mcp": true},
		"audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60},
	}); err != nil {
		t.Fatal(err)
	}

	var helloResp struct {
		Type        string        `json:"type"`
		SessionID   string        `json:"session_id"`
		AgentID     string        `json:"agentId"`
		Version     int           `json:"version"`
		Transport   string        `json:"transport"`
		AudioParams wsAudioParams `json:"audio_params"`
	}
	if err := conn.ReadJSON(&helloResp); err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if helloResp.Type != "hello" || helloResp.SessionID == "" || helloResp.AgentID != "local" ||
		helloResp.Version != 1 || helloResp.Transport != "websocket" ||
		helloResp.AudioParams.Format != "opus" || helloResp.AudioParams.SampleRate != 16000 ||
		helloResp.AudioParams.Channels != 1 || helloResp.AudioParams.FrameDuration != 60 {
		t.Fatalf("unexpected hello response: %+v", helloResp)
	}

	sess := awaitSession(t, started)

	// 2. Ping and the MCP handshake can arrive in either order. Complete both
	// before testing audio: ignoring initialize triggers a retry during abort.
	if err := conn.WriteJSON(map[string]any{"type": "ping"}); err != nil {
		t.Fatal(err)
	}
	var pong, initialized bool
	for !pong || !initialized {
		var frame struct {
			Type    string `json:"type"`
			Payload struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
			} `json:"payload"`
		}
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		switch {
		case frame.Type == "pong":
			pong = true
		case frame.Type == "mcp" && frame.Payload.Method == "initialize":
			if err := conn.WriteJSON(map[string]any{"type": "mcp", "payload": map[string]any{
				"jsonrpc": "2.0", "id": frame.Payload.ID, "result": map[string]any{
					"capabilities": map[string]any{"experimental": map[string]any{"memoryCatalog": "static-v2"}},
				},
			}}); err != nil {
				t.Fatal(err)
			}
		case frame.Type == "mcp" && frame.Payload.Method == "notifications/initialized":
			initialized = true
		default:
			t.Fatalf("unexpected handshake frame: %+v", frame)
		}
	}

	// 3. Send binary Opus uplink frame (60ms @ 16k = 960 samples)
	enc, err := opus.NewEncoder(16000, opus.ApplicationVOIP)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	pcmIn := make([]int16, 960)
	for i := range pcmIn {
		pcmIn[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	opusFrame, err := enc.Encode(pcmIn)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.BinaryMessage, opusFrame); err != nil {
		t.Fatal(err)
	}

	// 4. Send text, video_control, video_frame, abort
	if err := conn.WriteJSON(map[string]any{"type": "text", "text": "你好", "suppress_tts": true}); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(map[string]any{"type": "video_control", "state": "start"}); err != nil {
		t.Fatal(err)
	}
	jpegSample := []byte{0xff, 0xd8, 0xff, 0xd9}
	if err := conn.WriteJSON(map[string]any{
		"type":        "video_frame",
		"frame_index": 0,
		"timestamp":   1234,
		"image":       base64.StdEncoding.EncodeToString(jpegSample),
	}); err != nil {
		t.Fatal(err)
	}

	// Wait until fake session received all client inputs.
	deadline := time.Now().Add(wsTestTimeout)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		ready := len(sess.audio) == 1 && len(sess.texts) == 1 && len(sess.videoCtrls) == 1 && len(sess.images) == 1
		sess.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	func() {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		if len(sess.audio) != 1 || len(sess.audio[0]) != 960*2 {
			t.Fatalf("uplink audio: count=%d len=%d", len(sess.audio), func() int {
				if len(sess.audio) > 0 {
					return len(sess.audio[0])
				}
				return 0
			}())
		}
		if len(sess.texts) != 1 || sess.texts[0].text != "你好" || !sess.texts[0].textOnly {
			t.Fatalf("texts = %+v", sess.texts)
		}
		if len(sess.videoCtrls) != 1 || sess.videoCtrls[0] != "start" {
			t.Fatalf("videoCtrls = %+v", sess.videoCtrls)
		}
		if len(sess.images) != 1 || !bytes.Equal(sess.images[0], jpegSample) {
			t.Fatalf("images = %+v", sess.images)
		}
	}()

	// 5. Emit downlink transport events (stt, emotion, assistant transcript, tts start/sentence/audio(24k)/sentence_end/stop)
	pcm24k := make([]int16, 2400) // 100 ms @ 24kHz -> 1600 samples @ 16kHz -> 2 opus frames (960 + padded 640)
	for i := range pcm24k {
		pcm24k[i] = int16(10000 * math.Sin(2*math.Pi*520*float64(i)/24000))
	}
	var downlink sync.WaitGroup
	t.Cleanup(downlink.Wait) // On early failure close the socket and handler before joining.
	downlink.Go(func() {
		_ = sess.out.SendAsrResult("测试一下")
		_ = sess.out.SendLLMEmotionOnly("happy")
		_ = sess.out.Emit(transport.Event{Kind: transport.AssistantTranscript, Text: "听到了哦"})
		_ = sess.out.SendTtsStart()
		_ = sess.out.SendSentenceStart("听到了哦")
		_ = sess.out.SendAudio(opus.Int16ToPCM16LE(pcm24k))
		_ = sess.out.SendSentenceEnd("听到了哦")
		_ = sess.out.SendTtsStop()
	})

	dec, err := opus.NewDecoder(16000)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()

	var (
		gotSTT       string
		gotEmotion   string
		gotLLMText   string
		gotTTSStart  bool
		gotSentence  string
		gotSentEnd   bool
		gotTTSStop   bool
		audioFrames  int
		totalSamples int
	)

	for !gotTTSStop {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read downlink: %v", err)
		}
		if mt == websocket.BinaryMessage {
			pcm, err := dec.Decode(data)
			if err != nil {
				t.Fatalf("decode downlink opus: %v", err)
			}
			if len(pcm) != 960 {
				t.Fatalf("downlink opus frame samples=%d, want 960", len(pcm))
			}
			audioFrames++
			totalSamples += len(pcm)
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("unmarshal downlink JSON: %v", err)
		}
		switch m["type"] {
		case "stt":
			gotSTT, _ = m["text"].(string)
		case "llm":
			if e, ok := m["emotion"].(string); ok {
				gotEmotion = e
			}
			if txt, ok := m["text"].(string); ok && txt != "" {
				gotLLMText = txt
			}
		case "tts":
			switch m["state"] {
			case "start":
				gotTTSStart = true
			case "sentence_start":
				gotSentence, _ = m["text"].(string)
			case "sentence_end":
				gotSentEnd = true
			case "stop":
				gotTTSStop = true
			}
		}
	}

	downlink.Wait()
	if gotSTT != "测试一下" {
		t.Fatalf("gotSTT=%q", gotSTT)
	}
	if gotEmotion != "happy" || gotLLMText != "听到了哦" {
		t.Fatalf("llm emotion=%q text=%q", gotEmotion, gotLLMText)
	}
	if !gotTTSStart || gotSentence != "听到了哦" || !gotSentEnd || !gotTTSStop {
		t.Fatalf("tts flags: start=%v sent=%q end=%v stop=%v", gotTTSStart, gotSentence, gotSentEnd, gotTTSStop)
	}
	if audioFrames < 2 || totalSamples < 1600 {
		t.Fatalf("expected >=2 opus frames (>=1600 samples), got frames=%d samples=%d", audioFrames, totalSamples)
	}

	// 6. Abort calls Interrupt
	if err := conn.WriteJSON(map[string]any{"type": "abort"}); err != nil {
		t.Fatal(err)
	}
	// Read the immediate tts:stop emitted on idle abort
	var abortStop map[string]any
	if err := conn.ReadJSON(&abortStop); err != nil {
		t.Fatal(err)
	}
	if abortStop["type"] != "tts" || abortStop["state"] != "stop" {
		t.Fatalf("expected tts:stop after abort, got %+v", abortStop)
	}
	// handleAbort queues the stop before it invokes Interrupt.
	waitFor(t, "session Interrupt", func() bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return sess.interrupts > 0
	})
	sess.mu.Lock()
	interrupts := sess.interrupts
	sess.mu.Unlock()
	if interrupts != 1 {
		t.Fatalf("interrupts=%d, want 1", interrupts)
	}

	// 7. Goodbye closes session cleanly
	if err := conn.WriteJSON(map[string]any{"type": "goodbye"}); err != nil {
		t.Fatal(err)
	}
	var goodbye map[string]any
	if err := conn.ReadJSON(&goodbye); err != nil {
		t.Fatal(err)
	}
	if goodbye["type"] != "goodbye" {
		t.Fatalf("expected goodbye, got %+v", goodbye)
	}
	closed := time.NewTimer(10 * time.Second)
	defer closed.Stop()
	select {
	case <-sess.Done():
	case <-closed.C:
		t.Fatal("session was not closed on goodbye")
	}
}

func TestOpusDownlinkResampleChunkContinuity(t *testing.T) {
	dl, err := newOpusDownlink()
	if err != nil {
		t.Fatal(err)
	}
	defer dl.Close()

	dec, err := opus.NewDecoder(16000)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()

	// 180 ms @ 24 kHz = 4320 samples -> 2880 samples @ 16 kHz = exactly 3 frames of 960 samples.
	pcm24k := make([]int16, 4320)
	for i := range pcm24k {
		pcm24k[i] = int16(10000 * math.Sin(2*math.Pi*440*float64(i)/24000))
	}
	raw := opus.Int16ToPCM16LE(pcm24k)

	var frames [][]byte
	emit := func(pkt []byte) error {
		cp := make([]byte, len(pkt))
		copy(cp, pkt)
		frames = append(frames, cp)
		return nil
	}

	// Feed odd-sized chunks to test byte carry-over and fractional phase continuity.
	for off := 0; off < len(raw); {
		step := 333
		if off+step > len(raw) {
			step = len(raw) - off
		}
		if err := dl.WritePCM(raw[off:off+step], 24000, emit); err != nil {
			t.Fatal(err)
		}
		off += step
	}
	if err := dl.Flush(emit); err != nil {
		t.Fatal(err)
	}
	if len(frames) != 3 {
		t.Fatalf("emitted %d frames, want 3", len(frames))
	}
	for i, pkt := range frames {
		out, err := dec.Decode(pkt)
		if err != nil {
			t.Fatalf("frame %d decode: %v", i, err)
		}
		if len(out) != 960 {
			t.Fatalf("frame %d samples=%d, want 960", i, len(out))
		}
	}
}

func TestStartAndShutdown(t *testing.T) {
	webFS := fstest.MapFS{
		"index.html": {Data: []byte("<html><head></head><body>ok</body></html>")},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	srv, err := Start(ctx, Options{
		WebFS: webFS,
		SessionStarter: func(_ context.Context, _ SessionRequest, out transport.ServerTransport) (Session, error) {
			return newFakeSession(out), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	if !strings.HasPrefix(srv.URL, "http://127.0.0.1:") {
		t.Fatalf("unexpected URL %q", srv.URL)
	}
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent double close
	if err := srv.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestEmbeddedBrandAssets(t *testing.T) {
	distFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	h, err := NewHandler(Options{
		WebFS: distFS,
		SessionStarter: func(_ context.Context, _ SessionRequest, out transport.ServerTransport) (Session, error) {
			return newFakeSession(out), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	// GET /brand/Amadeus.png -> 200 image/png with PNG magic bytes and >1000 bytes
	resp, err := http.Get(ts.URL + "/brand/Amadeus.png")
	if err != nil {
		t.Fatal(err)
	}
	pngBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /brand/Amadeus.png status=%d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("GET /brand/Amadeus.png Content-Type=%q, want image/png", ct)
	}
	if !bytes.HasPrefix(pngBody, []byte{0x89, 'P', 'N', 'G'}) || len(pngBody) <= 1000 {
		t.Fatalf("GET /brand/Amadeus.png len=%d magic=%x, want PNG >1000 bytes", len(pngBody), pngBody[:min(len(pngBody), 8)])
	}

	// GET /brand/2.gif -> 200 image/gif with GIF89a magic bytes
	resp, err = http.Get(ts.URL + "/brand/2.gif")
	if err != nil {
		t.Fatal(err)
	}
	gifBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /brand/2.gif status=%d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/gif" {
		t.Fatalf("GET /brand/2.gif Content-Type=%q, want image/gif", ct)
	}
	if !bytes.HasPrefix(gifBody, []byte("GIF89a")) {
		t.Fatalf("GET /brand/2.gif magic=%q, want GIF89a", gifBody[:min(len(gifBody), 6)])
	}

	// GET / -> index.html references local brand paths and no external CDN URL
	resp, err = http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	indexBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	html := string(indexBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status=%d, want 200", resp.StatusCode)
	}
	if !strings.Contains(html, "brand/Amadeus.png") || !strings.Contains(html, "brand/2.gif") {
		t.Fatalf("GET / missing local brand references")
	}
	if strings.Contains(html, "myqcloud.com") {
		t.Fatalf("GET / still contains external myqcloud.com CDN URL")
	}

	// GET /brand/missing.png -> 404 (not index.html fallback)
	resp, err = http.Get(ts.URL + "/brand/missing.png")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /brand/missing.png status=%d, want 404", resp.StatusCode)
	}
}
