package appstate

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/internal/backend"
	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/internal/stage"
	"github.com/ai-poet/amadeus-system-new/internal/wsclient"
)

type memKV struct {
	m map[string]string
}

func (k *memKV) GetString(key string) (string, bool) {
	v, ok := k.m[key]
	return v, ok
}

func (k *memKV) SetString(key, val string) {
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[key] = val
}

func TestLocalMemoryLimitsDuplicateAndReadFailureGate(t *testing.T) {
	dir := t.TempDir()
	mem := NewLocalMemory(dir)
	if !mem.Ready() {
		t.Fatal("first run memory should be ready")
	}
	if err := mem.AddEntry(MemoryTargetUser, "喜欢 Dr Pepper"); err != nil {
		t.Fatalf("AddEntry: %v", err)
	}
	if err := mem.AddEntry(MemoryTargetUser, "喜欢 Dr Pepper"); err == nil {
		t.Fatal("duplicate entry must be rejected")
	}
	if err := mem.ReplaceEntry(MemoryTargetUser, "Dr Pepper", "最喜欢喝 Dr Pepper"); err != nil {
		t.Fatalf("ReplaceEntry: %v", err)
	}
	if hits := mem.Search("dr pepper"); len(hits) != 1 || !strings.Contains(hits[0], "[用户档案]") {
		t.Fatalf("Search unexpected: %v", hits)
	}
	if rendered := mem.Render(); !strings.Contains(rendered, "[用户档案") || !strings.Contains(rendered, "最喜欢喝 Dr Pepper") {
		t.Fatalf("Render unexpected: %q", rendered)
	}

	// Simulate disk read failure: replace memories/notes.md with a directory so ReadFile fails with EISDIR!
	badDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badDir, "memories", "notes.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	broken := NewLocalMemory(badDir)
	if broken.Ready() {
		t.Fatal("memory with non-ENOENT read error must remain unready")
	}
	if err := broken.AddEntry(MemoryTargetUser, "new fact"); err == nil {
		t.Fatal("writes must be refused when hydrate failed to avoid wiping disk memory")
	}
}

func TestSessionLogTombstonesAndGrouping(t *testing.T) {
	dir := t.TempDir()
	sl := NewSessionLog(dir)
	now := time.Now().UnixMilli()

	sl.LogMessage(SessionLogEntry{At: now - 3000, Role: "user", Text: "你好红莉栖", SessionID: "s1"})
	sl.LogMessage(SessionLogEntry{At: now - 2000, Role: "assistant", Text: "旧回答", SessionID: "s1"})
	sl.MarkAssistantReplaced(now - 2000)
	sl.LogMessage(SessionLogEntry{At: now - 1000, Role: "assistant", Text: "新回答", SessionID: "s1"})

	recent := sl.ReadRecent(20, 0, "s1")
	if len(recent) != 2 || recent[1].Text != "新回答" {
		t.Fatalf("timeline should hide replaced assistant message, got %+v", recent)
	}
	// Archive search still retains original text.
	if hits := sl.Search("旧回答", 5); len(hits) != 1 {
		t.Fatalf("archive search should find original text, got %+v", hits)
	}
	sessions := sl.ListSessions(10)
	if len(sessions) != 1 || sessions[0].SessionID != "s1" || sessions[0].Title != "你好红莉栖" {
		t.Fatalf("ListSessions unexpected: %+v", sessions)
	}
}

func TestPrefsDNDClockAndSanitizePhone(t *testing.T) {
	p := DefaultPrefs() // 00:30 - 07:00
	if p.ManagerBaseURL != "https://cyberspirit.io/xiaozhi" {
		t.Fatalf("DefaultPrefs ManagerBaseURL = %q, want production", p.ManagerBaseURL)
	}
	if p.RealtimeWSURL != "wss://realtime.cyberspirit.io/xiaozhi/v1" {
		t.Fatalf("DefaultPrefs RealtimeWSURL = %q, want production", p.RealtimeWSURL)
	}
	if !IsInDndPeriod(p, time.Date(2026, 12, 26, 2, 15, 0, 0, time.Local)) {
		t.Fatal("02:15 should be inside 00:30-07:00 DND")
	}
	if IsInDndPeriod(p, time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)) {
		t.Fatal("12:00 should be outside DND")
	}
	p.DNDStart, p.DNDEnd = "23:00", "06:00"
	if !IsInDndPeriod(p, time.Date(2026, 12, 26, 23, 30, 0, 0, time.Local)) {
		t.Fatal("23:30 should be inside overnight 23:00-06:00 DND")
	}
	if got := FormatClock(14, 5, false); got != "14:05" {
		t.Fatalf("24h clock = %q", got)
	}
	if got := FormatClock(14, 5, true); got != "下午 2:05" {
		t.Fatalf("12h clock = %q", got)
	}

	if _, ok := platform.SanitizePhoneNumber("*#06#"); ok {
		t.Fatal("USSD code must be rejected")
	}
	if got, ok := platform.SanitizePhoneNumber("+86 138-0013-8000"); !ok || got != "+8613800138000" {
		t.Fatalf("SanitizePhoneNumber = (%q, %v)", got, ok)
	}
	if call, ok := platform.ParseCallLink("amadeus://call?source=alarm&alarmId=7&message=起床啦"); !ok || call.Source != "alarm" || call.AlarmID != "7" || call.Message != "起床啦" {
		t.Fatalf("ParseCallLink = (%+v, %v)", call, ok)
	}
}

func TestMCPEndpointVisionRewriteAndConfirmGate(t *testing.T) {
	reg := NewToolRegistry()
	var confirmPrompted bool
	reg.SetConfirmResolver(func(t ToolDefinition, _ map[string]any) bool {
		confirmPrompted = true
		return false // simulate user rejecting sensitive call
	})
	_ = reg.Register(ToolDefinition{
		Name:        "self.phone.dial",
		Description: "dial",
		Confirm:     true,
		InputSchema: ToolInputSchema{
			Type:       "object",
			Properties: map[string]PropertySchema{"phone_number": {Type: "string"}},
			Required:   []string{"phone_number"},
		},
		Handler: func(context.Context, map[string]any) (string, error) { return "dialed", nil },
	})

	ep := NewMCPEndpoint(reg)
	var sent []map[string]any
	ep.Attach(func(p any) error {
		raw, _ := json.Marshal(p)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		sent = append(sent, m)
		return nil
	}, "wss://realtime.cyberspirit.io/xiaozhi/v1")

	initParams, _ := json.Marshal(map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities": map[string]any{
			"vision": map[string]any{
				"url":   "http://127.0.0.1:8989/xiaozhi/api/vision",
				"token": "vtok",
			},
		},
	})
	ep.Handle(context.Background(), wsclient.JSONRPCMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage("1"),
		Method:  "initialize",
		Params:  initParams,
	})
	vis := ep.VisionEndpoint()
	if vis == nil || vis.URL != "https://realtime.cyberspirit.io/xiaozhi/api/vision" || vis.Token != "vtok" {
		t.Fatalf("VisionEndpoint rewrite failed: %+v", vis)
	}

	// Sensitive tool call rejected by user confirm dialog
	res := reg.Call(context.Background(), "self.phone.dial", map[string]any{"phone_number": "13800138000"})
	if !confirmPrompted || !res.IsError {
		t.Fatalf("expected confirm rejection, prompted=%v res=%+v", confirmPrompted, res)
	}
}

func TestNullpoChainAndGuestChatController(t *testing.T) {
	kv := &memKV{}
	for i := 1; i <= 9; i++ {
		line := TriggerNullpo(kv)
		if i < 5 && line.Emotion != stage.EmotionSurprised {
			t.Fatalf("step %d expected Gah surprised, got %+v", i, line)
		}
		if i == 9 && !strings.Contains(line.Text, "来早点") {
			t.Fatalf("step 9 expected Holy Cow line, got %+v", line)
		}
	}
	// Reset after 9th trigger -> 10th goes back to Gah!
	if line := TriggerNullpo(kv); line.Emotion != stage.EmotionSurprised {
		t.Fatalf("expected reset to Gah after 9th trigger, got %+v", line)
	}

	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	// Unauthenticated cloud mode handles nullpo & guest replies locally with zero network.
	if err := ctrl.SendText("ぬるぽ", false); err != nil {
		t.Fatalf("SendText(nullpo): %v", err)
	}
	snap := ctrl.Snapshot()
	if len(snap.Messages) != 2 || snap.Messages[1].Role != "assistant" {
		t.Fatalf("unexpected nullpo messages: %+v", snap.Messages)
	}
}

type fakeVideoFrame struct {
	idx  int
	tsMS int64
	jpeg []byte
}

type fakeTransport struct {
	mu       sync.Mutex
	events   chan backend.RealtimeEvent
	frames   []fakeVideoFrame
	controls []string
	sendErr  error
	texts    []backend.TextTurn
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{events: make(chan backend.RealtimeEvent, 16)}
}

func (f *fakeTransport) Mode() backend.BackendMode                                  { return backend.ModeCloud }
func (f *fakeTransport) Connect(context.Context, backend.ConnectConfig) error       { return nil }
func (f *fakeTransport) Disconnect() error                                          { return nil }
func (f *fakeTransport) ReconnectNow() error                                        { return nil }
func (f *fakeTransport) SetListenMode(wsclient.ListenMode)                          {}
func (f *fakeTransport) SendListen(string, wsclient.ListenMode, *string) error      { return nil }
func (f *fakeTransport) SendText(turn backend.TextTurn) error {
	f.mu.Lock()
	f.texts = append(f.texts, turn)
	err := f.sendErr
	f.mu.Unlock()
	return err
}
func (f *fakeTransport) SendRegenerate(backend.RegenerateTurn) error                { return nil }
func (f *fakeTransport) SendImage(backend.ImageTurn) error                          { return nil }
func (f *fakeTransport) SendAudioPCM16([]int16) error                               { return nil }
func (f *fakeTransport) FlushAudioSilence() error                                   { return nil }
func (f *fakeTransport) SendAbort(string) error                                     { return nil }
func (f *fakeTransport) SendScreenState(string, json.RawMessage) error              { return nil }
func (f *fakeTransport) SendPresence(string) error                                  { return nil }
func (f *fakeTransport) SendMCP(any) error                                          { return nil }
func (f *fakeTransport) Events() <-chan backend.RealtimeEvent                       { return f.events }

func (f *fakeTransport) SendVideoControl(action string) error {
	f.mu.Lock()
	f.controls = append(f.controls, action)
	f.mu.Unlock()
	return nil
}

func (f *fakeTransport) SendVideoFrame(index int, tsMS int64, jpeg []byte) error {
	f.mu.Lock()
	cp := append([]byte(nil), jpeg...)
	f.frames = append(f.frames, fakeVideoFrame{idx: index, tsMS: tsMS, jpeg: cp})
	f.mu.Unlock()
	return nil
}

func TestAppControllerSendVideoFrameConnectedAndDisconnected(t *testing.T) {
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	// Nil transport & idle state: no panic, silently ignored.
	if err := ctrl.SendVideoFrame(1, 1000, []byte{0xff, 0xd8}); err != nil {
		t.Fatalf("SendVideoFrame when disconnected returned err: %v", err)
	}
	if err := ctrl.SendVideoControl("start"); err != nil {
		t.Fatalf("SendVideoControl when disconnected returned err: %v", err)
	}

	ft := newFakeTransport()
	ctrl.mu.Lock()
	ctrl.transport = ft
	ctrl.connection = wsclient.StateConnecting
	ctrl.mu.Unlock()

	// Not yet connected -> dropped silently.
	if err := ctrl.SendVideoFrame(1, 1000, []byte{0xff, 0xd8}); err != nil {
		t.Fatalf("SendVideoFrame while connecting: %v", err)
	}
	if len(ft.frames) != 0 {
		t.Fatalf("expected 0 frames while connecting, got %d", len(ft.frames))
	}

	// Connected -> forwarded cleanly.
	ctrl.mu.Lock()
	ctrl.connection = wsclient.StateConnected
	ctrl.mu.Unlock()

	payload := []byte{0xff, 0xd8, 0xff, 0xd9}
	if err := ctrl.SendVideoControl("start"); err != nil {
		t.Fatalf("SendVideoControl(start): %v", err)
	}
	if err := ctrl.SendVideoFrame(2, 1700000000000, payload); err != nil {
		t.Fatalf("SendVideoFrame while connected: %v", err)
	}
	if err := ctrl.SendVideoFrame(3, 1700000003000, nil); err != nil {
		t.Fatalf("empty JPEG should be ignored cleanly: %v", err)
	}
	if err := ctrl.SendVideoControl("stop"); err != nil {
		t.Fatalf("SendVideoControl(stop): %v", err)
	}

	ft.mu.Lock()
	defer ft.mu.Unlock()
	if len(ft.frames) != 1 || ft.frames[0].idx != 2 || ft.frames[0].tsMS != 1700000000000 || !bytes.Equal(ft.frames[0].jpeg, payload) {
		t.Fatalf("unexpected forwarded frames: %+v", ft.frames)
	}
	if len(ft.controls) != 2 || ft.controls[0] != "start" || ft.controls[1] != "stop" {
		t.Fatalf("unexpected video controls: %+v", ft.controls)
	}
}

func TestSkinStoreSelectSuccessAndFailureRollback(t *testing.T) {
	failServer := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/xiaozhi/api/skin-config/selection" {
			http.NotFound(w, r)
			return
		}
		if failServer {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "服务繁忙", "data": nil})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"msg":  "ok",
			"data": map[string]any{
				"current":     "christmas",
				"effective":   "christmas",
				"skinVersion": 2,
			},
		})
	}))
	defer srv.Close()

	kv := &memKV{}
	api := cloudapi.NewClient(srv.URL+"/xiaozhi", srv.Client())
	store := NewSkinStore(api, kv)

	var changes []stage.SkinID
	store.SetOnChange(func(sk stage.SkinID) { changes = append(changes, sk) })

	// 1. Server failure must return error and NOT mutate state or KV.
	if err := store.Select(context.Background(), stage.SkinChristmas, true); err == nil {
		t.Fatal("expected error when server rejects skin selection")
	}
	if store.Current() != stage.SkinDefault {
		t.Fatalf("skin mutated on failure: got %q, want default", store.Current())
	}
	if raw, ok := kv.GetString(storageSkinChoice); ok && raw != "" {
		t.Fatalf("KV mutated on failure: %q", raw)
	}
	if len(changes) != 0 {
		t.Fatalf("onChange fired on failure: %v", changes)
	}

	// 2. Server success updates skin, version, KV, and notifies listener.
	failServer = false
	if err := store.Select(context.Background(), stage.SkinChristmas, true); err != nil {
		t.Fatalf("Select(christmas) unexpected error: %v", err)
	}
	if store.Current() != stage.SkinChristmas || store.Version() != 2 {
		t.Fatalf("unexpected state after success: skin=%q ver=%d", store.Current(), store.Version())
	}
	if raw, _ := kv.GetString(storageSkinChoice); raw != string(stage.SkinChristmas) {
		t.Fatalf("KV not updated: %q", raw)
	}
	if len(changes) != 1 || changes[0] != stage.SkinChristmas {
		t.Fatalf("unexpected changes: %v", changes)
	}

	// 3. Guest mode (loggedIn=false) updates locally without network.
	failServer = true
	if err := store.Select(context.Background(), stage.SkinDefault, false); err != nil {
		t.Fatalf("guest Select(default) unexpected error: %v", err)
	}
	if store.Current() != stage.SkinDefault {
		t.Fatalf("guest skin not updated: %q", store.Current())
	}
}

func TestSendTextGuestAndDisconnectedSurfacesErrorAndNeverHangs(t *testing.T) {
	// 1. Unauthenticated Cloud mode (guest) -> error + toast, no awaitingReply, user message kept.
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	if err := ctrl.SendText("ping test 123", true); err == nil {
		t.Fatal("guest cloud SendText must return error instead of silent wait")
	}
	snap := ctrl.Snapshot()
	if snap.AwaitingReply {
		t.Fatal("guest cloud SendText must not leave AwaitingReply=true")
	}
	if snap.LastSendError == "" {
		t.Fatal("guest cloud SendText must populate LastSendError")
	}
	if len(snap.Toasts) == 0 || snap.Toasts[len(snap.Toasts)-1].Kind != "error" {
		t.Fatalf("expected error toast, got %+v", snap.Toasts)
	}
	if len(snap.Messages) != 1 || snap.Messages[0].Text != "ping test 123" {
		t.Fatalf("user message should be preserved in timeline, got %+v", snap.Messages)
	}

	// 2. Local direct mode with nil/failed transport -> clear Chinese error, no awaitingReply.
	ctrl.Prefs.Update(func(p *AppPrefs) { p.BackendMode = backend.ModeLocal })
	if err := ctrl.SendText("hello local", true); err == nil {
		t.Fatal("disconnected local SendText must return error")
	}
	snap = ctrl.Snapshot()
	if snap.AwaitingReply {
		t.Fatal("disconnected local SendText must not leave AwaitingReply=true")
	}
	if !strings.Contains(snap.LastSendError, "本地直连") {
		t.Fatalf("expected Chinese local-mode error, got %q", snap.LastSendError)
	}

	// 3. Transport SendText returns an error -> resets awaitingReply and surfaces error.
	ft := newFakeTransport()
	ft.sendErr = os.ErrClosed
	ctrl.mu.Lock()
	ctrl.transport = ft
	ctrl.connection = wsclient.StateConnected
	ctrl.mu.Unlock()

	if err := ctrl.SendText("hello fail", true); err == nil {
		t.Fatal("expected error from failing transport.SendText")
	}
	snap = ctrl.Snapshot()
	if snap.AwaitingReply {
		t.Fatal("failed transport.SendText must reset AwaitingReply")
	}
	if snap.LastSendError == "" {
		t.Fatal("failed transport.SendText must set LastSendError")
	}

	// 4. Fatal EventError (missing local config) & EventState(StateFailed) clear awaitingReply & pending bubble.
	ft.sendErr = nil
	if err := ctrl.SendText("trigger wait", true); err != nil {
		t.Fatalf("SendText failed unexpectedly: %v", err)
	}
	ctrl.mu.Lock()
	ctrl.appendOrConcatAssistantLocked("半句回复")
	ctrl.mu.Unlock()

	ctrl.handleRealtimeEvent(backend.RealtimeEvent{
		Kind:  backend.EventError,
		Text:  "read local config: open /root/.amadeus/config.json: no such file or directory",
		Fatal: true,
	})
	snap = ctrl.Snapshot()
	if snap.AwaitingReply {
		t.Fatal("fatal EventError must clear AwaitingReply")
	}
	if !strings.Contains(snap.LastSendError, "本地直连配置文件") {
		t.Fatalf("expected friendly Chinese local config error, got %q", snap.LastSendError)
	}
	last := snap.Messages[len(snap.Messages)-1]
	if last.Role != "assistant" || last.Pending || !last.Failed {
		t.Fatalf("pending assistant should be marked Failed on fatal error, got %+v", last)
	}
}

func TestSendTextAwaitReplyFuseTimeout(t *testing.T) {
	origFuse := awaitingReplyFuse
	awaitingReplyFuse = 80 * time.Millisecond
	defer func() { awaitingReplyFuse = origFuse }()

	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()
	ctrl.Prefs.Update(func(p *AppPrefs) { p.BackendMode = backend.ModeLocal })

	ft := newFakeTransport()
	ctrl.mu.Lock()
	ctrl.transport = ft
	ctrl.connection = wsclient.StateConnected
	ctrl.mu.Unlock()

	if err := ctrl.SendText("wait timeout", true); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if !ctrl.Snapshot().AwaitingReply {
		t.Fatal("expected AwaitingReply=true immediately after SendText")
	}
	ctrl.mu.Lock()
	ctrl.appendOrConcatAssistantLocked("流式一半")
	ctrl.mu.Unlock()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !ctrl.Snapshot().AwaitingReply {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	snap := ctrl.Snapshot()
	if snap.AwaitingReply {
		t.Fatal("awaitingReplyFuse did not reset AwaitingReply")
	}
	if !strings.Contains(snap.LastSendError, "超时") {
		t.Fatalf("expected timeout error in LastSendError, got %q", snap.LastSendError)
	}
	last := snap.Messages[len(snap.Messages)-1]
	if last.Role != "assistant" || last.Pending || !last.Failed {
		t.Fatalf("pending streaming bubble must be marked Failed after fuse timeout, got %+v", last)
	}
}

func TestPermissionsSeenPersistence(t *testing.T) {
	kv := &memKV{}
	ctrl := NewAppController(ControllerOptions{KV: kv, DataDir: t.TempDir()})
	defer ctrl.Close()

	if ctrl.PermissionsSeen() {
		t.Fatal("PermissionsSeen should default to false")
	}
	ctrl.MarkPermissionsSeen()
	if !ctrl.PermissionsSeen() {
		t.Fatal("PermissionsSeen should be true after MarkPermissionsSeen")
	}
	if raw, ok := kv.GetString(permissionsSeenKey); !ok || raw != "1" {
		t.Fatalf("expected KV key %q = 1, got (%q, %v)", permissionsSeenKey, raw, ok)
	}
}

func TestGuest401DoesNotToastSessionExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "msg": "unauthorized", "data": nil})
	}))
	defer srv.Close()

	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()
	ctrl.Prefs.Update(func(p *AppPrefs) { p.ManagerBaseURL = srv.URL })

	// 1. Guest (never logged in) calling an auth-gated endpoint must NOT toast "登录已过期".
	if _, err := ctrl.API.ModelPricingList(context.Background(), "LLM"); err == nil {
		t.Fatal("expected 401 error from test server")
	}
	for _, toast := range ctrl.Snapshot().Toasts {
		if strings.Contains(toast.Text, "登录已过期") {
			t.Fatalf("guest must not receive session-expired toast, got %+v", toast)
		}
	}

	// 2. Logged-in user receiving 401 SHOULD be logged out and notified "登录已过期，请重新登录".
	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-live", UserID: "7"})
	if !ctrl.Auth.IsLoggedIn() {
		t.Fatal("expected logged-in state after SetSession")
	}
	if _, err := ctrl.API.ModelPricingList(context.Background(), "LLM"); err == nil {
		t.Fatal("expected 401 error for expired token")
	}
	if ctrl.Auth.IsLoggedIn() {
		t.Fatal("expected 401 on authenticated session to log user out")
	}
	foundExpired := false
	for _, toast := range ctrl.Snapshot().Toasts {
		if strings.Contains(toast.Text, "登录已过期") {
			foundExpired = true
			break
		}
	}
	if !foundExpired {
		t.Fatalf("expected session-expired toast for authenticated 401, got %+v", ctrl.Snapshot().Toasts)
	}
}

func TestUserFacingError(t *testing.T) {
	cases := []struct {
		raw  string
		kind string
		want string
	}{
		{"microphone: unavailable: snd_pcm_open failed (-2)", "mic", "未检测到可用麦克风"},
		{"microphone: permission denied", "mic", "未获得麦克风权限"},
		{"read local config: open /root/.amadeus/config.json: no such file or directory", "realtime", "本地直连配置文件"},
		{"v4l2: cannot open /dev/video0", "camera", "摄像头暂不可用"},
		{"dial tcp 127.0.0.1:9999: connect: connection refused", "realtime", "网络连接异常"},
		{"余额不足，请先充值", "realtime", "余额不足，请先充值"},
		{"unexpected internal panic xyz", "realtime", "实时服务连接失败"},
	}
	for _, tc := range cases {
		got := UserFacingError(tc.raw, tc.kind)
		if !strings.Contains(got, tc.want) {
			t.Errorf("UserFacingError(%q, %q) = %q, want substring %q", tc.raw, tc.kind, got, tc.want)
		}
		if strings.Contains(got, "snd_pcm") || strings.Contains(got, "read local config") {
			t.Errorf("UserFacingError(%q, %q) leaked raw internal error: %q", tc.raw, tc.kind, got)
		}
	}
}

func TestPendingRedeemCode(t *testing.T) {
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	if ctrl.PendingRedeemCode() != "" {
		t.Fatal("initial PendingRedeemCode should be empty")
	}
	ctrl.SetPendingRedeemCode("  TESTCODE  ")
	if got := ctrl.PendingRedeemCode(); got != "TESTCODE" {
		t.Fatalf("PendingRedeemCode = %q, want TESTCODE", got)
	}
	if got := ctrl.ConsumePendingRedeemCode(); got != "TESTCODE" {
		t.Fatalf("ConsumePendingRedeemCode = %q, want TESTCODE", got)
	}
	if got := ctrl.PendingRedeemCode(); got != "" {
		t.Fatalf("PendingRedeemCode after consume = %q, want empty", got)
	}
}
