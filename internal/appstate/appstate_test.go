package appstate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	mu              sync.Mutex
	mode            backend.BackendMode
	events          chan backend.RealtimeEvent
	frames          []fakeVideoFrame
	controls        []string
	videoOrder      []string
	videoFrameDelay time.Duration
	sendErr         error
	disconnectErr   error
	disconnected    bool
	texts           []backend.TextTurn
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{
		mode:   backend.ModeCloud,
		events: make(chan backend.RealtimeEvent, 16),
	}
}

func (f *fakeTransport) Mode() backend.BackendMode {
	if f.mode != "" {
		return f.mode
	}
	return backend.ModeCloud
}
func (f *fakeTransport) Connect(context.Context, backend.ConnectConfig) error { return nil }
func (f *fakeTransport) Disconnect() error {
	f.mu.Lock()
	f.disconnected = true
	err := f.disconnectErr
	f.mu.Unlock()
	return err
}
func (f *fakeTransport) ReconnectNow() error                                   { return nil }
func (f *fakeTransport) SetListenMode(wsclient.ListenMode)                     {}
func (f *fakeTransport) SendListen(string, wsclient.ListenMode, *string) error { return nil }
func (f *fakeTransport) SendText(turn backend.TextTurn) error {
	f.mu.Lock()
	f.texts = append(f.texts, turn)
	err := f.sendErr
	f.mu.Unlock()
	return err
}
func (f *fakeTransport) SendRegenerate(backend.RegenerateTurn) error   { return nil }
func (f *fakeTransport) SendImage(backend.ImageTurn) error             { return nil }
func (f *fakeTransport) SendAudioPCM16([]int16) error                  { return nil }
func (f *fakeTransport) FlushAudioSilence() error                      { return nil }
func (f *fakeTransport) SendAbort(string) error                        { return nil }
func (f *fakeTransport) SendScreenState(string, json.RawMessage) error { return nil }
func (f *fakeTransport) SendPresence(string) error                     { return nil }
func (f *fakeTransport) SendMCP(any) error                             { return nil }
func (f *fakeTransport) Events() <-chan backend.RealtimeEvent          { return f.events }

func (f *fakeTransport) SendVideoControl(action string) error {
	f.mu.Lock()
	f.controls = append(f.controls, action)
	f.videoOrder = append(f.videoOrder, action)
	f.mu.Unlock()
	return nil
}

func (f *fakeTransport) SendVideoFrame(index int, tsMS int64, jpeg []byte) error {
	f.mu.Lock()
	delay := f.videoFrameDelay
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	f.mu.Lock()
	cp := append([]byte(nil), jpeg...)
	f.frames = append(f.frames, fakeVideoFrame{idx: index, tsMS: tsMS, jpeg: cp})
	f.videoOrder = append(f.videoOrder, "frame")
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
	// 1. Unauthenticated Cloud mode (guest) -> error + toast, no awaitingReply, NOT written to history/SessionLog.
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
	if len(snap.Messages) != 0 {
		t.Fatalf("guest precheck failure must not write user message to timeline, got %+v", snap.Messages)
	}
	if recent := ctrl.SessionLog.ReadRecent(20, 0, ""); len(recent) != 0 {
		t.Fatalf("guest precheck failure must not write to SessionLog, got %+v", recent)
	}

	// 2. Local direct mode with nil/failed transport -> clear Chinese error, no awaitingReply, NOT written to history.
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
	if len(snap.Messages) != 0 {
		t.Fatalf("disconnected precheck failure must not write user message to timeline, got %+v", snap.Messages)
	}
	if recent := ctrl.SessionLog.ReadRecent(20, 0, ""); len(recent) != 0 {
		t.Fatalf("disconnected precheck failure must not write to SessionLog, got %+v", recent)
	}

	// 3. Transport SendText returns an error -> resets awaitingReply and surfaces error.
	ft := newFakeTransport()
	ft.mode = backend.ModeLocal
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
	ft.mode = backend.ModeLocal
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

	// 1b. 持久登录（KV/Secrets 恢复的 token）收到携带其代际的 401 仍应被视为过期并登出。
	kv := &memKV{m: map[string]string{"token": "tok-persisted-kv"}}
	ctrl2 := NewAppController(ControllerOptions{KV: kv, DataDir: t.TempDir()})
	defer ctrl2.Close()
	ctrl2.Prefs.Update(func(p *AppPrefs) { p.ManagerBaseURL = srv.URL })
	if !ctrl2.Auth.IsLoggedIn() {
		t.Fatal("persisted token should hydrate logged in")
	}
	if _, err := ctrl2.API.ModelPricingList(context.Background(), "LLM"); err == nil {
		t.Fatal("expected 401 for persisted token")
	}
	if ctrl2.Auth.IsLoggedIn() {
		t.Fatal("401 for the hydrated session's own generation must log the user out")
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
		{"read local config: open /root/.amadeus/config.json: permission denied", "realtime", "权限"},
		{"麦克风被其他应用占用", "mic", "麦克风被其他应用占用"},
		{"read local config: open /root/.amadeus/config.json: invalid character '}' looking for beginning of value", "realtime", "格式"},
		{"", "realtime", "实时服务连接失败"},
		{"配置错误 eof", "realtime", "配置错误 eof"},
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

func TestLate401FromGuestOrPreviousSessionDoesNotLogoutNewSession(t *testing.T) {
	guestEntered := make(chan struct{})
	guestRelease := make(chan struct{})
	tok1Entered := make(chan struct{})
	tok1Release := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch auth {
		case "":
			close(guestEntered)
			<-guestRelease
		case "Bearer tok-1":
			close(tok1Entered)
			<-tok1Release
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "msg": "unauthorized", "data": nil})
	}))
	defer srv.Close()

	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()
	ctrl.Prefs.Update(func(p *AppPrefs) { p.ManagerBaseURL = srv.URL })

	countExpiredToasts := func() int {
		n := 0
		for _, toast := range ctrl.Snapshot().Toasts {
			if strings.Contains(toast.Text, "登录已过期") {
				n++
			}
		}
		return n
	}

	// 1. In-flight guest request A -> user logs in with tok-1 -> A returns 401 -> must NOT log out tok-1.
	doneA := make(chan error, 1)
	go func() {
		_, err := ctrl.API.ModelPricingList(context.Background(), "LLM")
		doneA <- err
	}()
	<-guestEntered

	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-1", UserID: "1"})
	close(guestRelease)
	if err := <-doneA; err == nil {
		t.Fatal("expected 401 error for guest request A")
	}
	if !ctrl.Auth.IsLoggedIn() || ctrl.Auth.Token() != "tok-1" {
		t.Fatalf("late guest 401 logged out new session: loggedIn=%v tok=%q", ctrl.Auth.IsLoggedIn(), ctrl.Auth.Token())
	}
	if n := countExpiredToasts(); n != 0 {
		t.Fatalf("late guest 401 must not toast session expired, got %d", n)
	}

	// 2. In-flight tok-1 request B -> user switches to tok-2 -> B returns 401 -> must NOT log out tok-2.
	doneB := make(chan error, 1)
	go func() {
		_, err := ctrl.API.ModelPricingList(context.Background(), "LLM")
		doneB <- err
	}()
	<-tok1Entered

	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-2", UserID: "2"})
	close(tok1Release)
	if err := <-doneB; err == nil {
		t.Fatal("expected 401 error for tok-1 request B")
	}
	if !ctrl.Auth.IsLoggedIn() || ctrl.Auth.Token() != "tok-2" {
		t.Fatalf("late previous-session 401 logged out new session: loggedIn=%v tok=%q", ctrl.Auth.IsLoggedIn(), ctrl.Auth.Token())
	}
	if n := countExpiredToasts(); n != 0 {
		t.Fatalf("late previous-session 401 must not toast session expired, got %d", n)
	}

	// 3. Current session tok-2 request C returns 401 -> MUST log out and toast once.
	if _, err := ctrl.API.ModelPricingList(context.Background(), "LLM"); err == nil {
		t.Fatal("expected 401 error for tok-2 request C")
	}
	if ctrl.Auth.IsLoggedIn() {
		t.Fatal("current session 401 must log user out")
	}
	if n := countExpiredToasts(); n != 1 {
		t.Fatalf("expected exactly 1 session-expired toast for current session 401, got %d", n)
	}

	// 4. Verify Hydrate assigns non-zero gen=1 for persisted session and rotateSession preserves generation.
	kv := &memKV{m: map[string]string{"token": "persisted-tok"}}
	auth2 := NewAuthStore(nil, kv, nil)
	if auth2.AuthGeneration() != 1 {
		t.Fatalf("Hydrate with persisted token must set gen=1, got %d", auth2.AuthGeneration())
	}
	auth2.rotateSession(&cloudapi.LoginResponse{Token: "rotated-tok", Expire: 3600})
	if auth2.AuthGeneration() != 1 || auth2.Token() != "rotated-tok" {
		t.Fatalf("rotateSession must preserve gen=1, got gen=%d tok=%q", auth2.AuthGeneration(), auth2.Token())
	}
}

func TestSwitchBackendModeLocalDropsCloudTransport(t *testing.T) {
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()
	// Point local config to a non-existent file so LocalDirectTransport deterministically fails fast.
	ctrl.Prefs.Update(func(p *AppPrefs) {
		p.LocalConfigPath = filepath.Join(t.TempDir(), "missing-config.json")
	})

	cloudFake := newFakeTransport()
	cloudFake.mode = backend.ModeCloud
	if err := ctrl.attachAndConnect(context.Background(), cloudFake, backend.ConnectConfig{Mode: backend.ModeCloud}); err != nil {
		t.Fatalf("attachAndConnect cloud fake: %v", err)
	}
	ctrl.mu.Lock()
	ctrl.connection = wsclient.StateConnected
	ctrl.mu.Unlock()

	// Switch to local mode: old cloud transport must be disconnected, Prefs updated to ModeLocal.
	_ = ctrl.SwitchBackendMode(context.Background(), backend.ModeLocal)

	if got := ctrl.Prefs.Get().BackendMode; got != backend.ModeLocal {
		t.Fatalf("Prefs.BackendMode = %q, want %q", got, backend.ModeLocal)
	}
	cloudFake.mu.Lock()
	wasDisc := cloudFake.disconnected
	cloudFake.mu.Unlock()
	if !wasDisc {
		t.Fatal("old cloud transport must be Disconnected on SwitchBackendMode(ModeLocal)")
	}
	ctrl.mu.RLock()
	curTr := ctrl.transport
	curConn := ctrl.connection
	ctrl.mu.RUnlock()
	if curTr == cloudFake {
		t.Fatal("controller.transport must no longer reference old cloud transport")
	}
	if curTr != nil && curTr.Mode() != backend.ModeLocal {
		t.Fatalf("controller.transport.Mode() = %q, want %q", curTr.Mode(), backend.ModeLocal)
	}
	if curConn == wsclient.StateConnected {
		t.Fatalf("connection must not remain Connected after switching to unavailable local config")
	}

	// Sending text must never reach the disconnected cloud fake.
	if err := ctrl.SendText("after switch", true); err == nil {
		t.Fatal("SendText should fail when local transport is not connected")
	}
	cloudFake.mu.Lock()
	cloudTexts := len(cloudFake.texts)
	cloudFake.mu.Unlock()
	if cloudTexts != 0 {
		t.Fatalf("old cloud transport received %d texts after switch, want 0", cloudTexts)
	}

	// Disconnect failure must roll back BackendMode and return error.
	errFake := newFakeTransport()
	errFake.mode = backend.ModeLocal
	errFake.disconnectErr = errors.New("disconnect boom")
	ctrl.mu.Lock()
	ctrl.transport = errFake
	ctrl.mu.Unlock()
	if err := ctrl.SwitchBackendMode(context.Background(), backend.ModeCloud); err == nil {
		t.Fatal("expected error when old transport Disconnect fails")
	}
	if got := ctrl.Prefs.Get().BackendMode; got != backend.ModeLocal {
		t.Fatalf("BackendMode must roll back to %q on Disconnect error, got %q", backend.ModeLocal, got)
	}
}

func TestSendTextRejectsModeMismatchTransport(t *testing.T) {
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	ctrl.Prefs.Update(func(p *AppPrefs) { p.BackendMode = backend.ModeLocal })
	cloudFake := newFakeTransport()
	cloudFake.mode = backend.ModeCloud
	ctrl.mu.Lock()
	ctrl.transport = cloudFake
	ctrl.connection = wsclient.StateConnected
	ctrl.mu.Unlock()

	if err := ctrl.SendText("should not send", true); err == nil {
		t.Fatal("SendText must reject transport whose Mode() != Prefs.BackendMode")
	}
	cloudFake.mu.Lock()
	gotTexts := len(cloudFake.texts)
	cloudFake.mu.Unlock()
	if gotTexts != 0 {
		t.Fatalf("mismatched transport received %d texts, want 0", gotTexts)
	}
	snap := ctrl.Snapshot()
	if snap.LastSendError == "" || !strings.Contains(snap.LastSendError, "后端模式已切换") {
		t.Fatalf("expected mode mismatch LastSendError, got %q", snap.LastSendError)
	}
	if len(snap.Messages) != 0 {
		t.Fatalf("mode mismatch precheck failure must not append message, got %+v", snap.Messages)
	}
}

func TestSwitchBackendModeCloudRequiresLogin(t *testing.T) {
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()
	ctrl.Prefs.Update(func(p *AppPrefs) { p.BackendMode = backend.ModeLocal })

	if err := ctrl.SwitchBackendMode(context.Background(), backend.ModeCloud); err != nil {
		t.Fatalf("SwitchBackendMode(ModeCloud) while logged out returned err: %v", err)
	}
	if got := ctrl.Prefs.Get().BackendMode; got != backend.ModeCloud {
		t.Fatalf("Prefs.BackendMode = %q, want %q", got, backend.ModeCloud)
	}
	ctrl.mu.RLock()
	tr := ctrl.transport
	conn := ctrl.connection
	ctrl.mu.RUnlock()
	if tr != nil || conn == wsclient.StateConnected {
		t.Fatalf("unauthenticated switch to cloud must stay disconnected: tr=%v conn=%s", tr, conn)
	}
}

func TestLateEventsFromDisconnectedTransportIgnored(t *testing.T) {
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	fakeA := newFakeTransport()
	if err := ctrl.attachAndConnect(context.Background(), fakeA, backend.ConnectConfig{Mode: backend.ModeCloud}); err != nil {
		t.Fatalf("attach fakeA: %v", err)
	}
	fakeA.events <- backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateConnected}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && ctrl.Snapshot().Connection != wsclient.StateConnected {
		time.Sleep(10 * time.Millisecond)
	}
	if ctrl.Snapshot().Connection != wsclient.StateConnected {
		t.Fatalf("expected Connected from fakeA, got %s", ctrl.Snapshot().Connection)
	}

	ctrl.Disconnect()

	fakeB := newFakeTransport()
	if err := ctrl.attachAndConnect(context.Background(), fakeB, backend.ConnectConfig{Mode: backend.ModeCloud}); err != nil {
		t.Fatalf("attach fakeB: %v", err)
	}
	fakeB.events <- backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateConnected}
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && ctrl.Snapshot().Connection != wsclient.StateConnected {
		time.Sleep(10 * time.Millisecond)
	}

	// Late events from stale transport A must not mutate controller connection state.
	fakeA.events <- backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateClosed}
	fakeA.events <- backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateFailed}
	// Also test direct stale-seq call simulating a racing handleRealtimeEventForSeq from A.
	ctrl.handleRealtimeEventForSeq(1, backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateClosed})

	time.Sleep(60 * time.Millisecond)
	if got := ctrl.Snapshot().Connection; got != wsclient.StateConnected {
		t.Fatalf("stale transport A mutated controller connection to %s, want Connected", got)
	}
}

func TestStreamingTTSEventsKeepTimeoutProtection(t *testing.T) {
	origAwait := awaitingReplyFuse
	origStream := streamIdleFuse
	awaitingReplyFuse = 80 * time.Millisecond
	streamIdleFuse = 80 * time.Millisecond
	defer func() {
		awaitingReplyFuse = origAwait
		streamIdleFuse = origStream
	}()

	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()
	ctrl.Prefs.Update(func(p *AppPrefs) { p.BackendMode = backend.ModeLocal })

	ft := newFakeTransport()
	ft.mode = backend.ModeLocal
	ctrl.mu.Lock()
	ctrl.transport = ft
	ctrl.connection = wsclient.StateConnected
	ctrl.mu.Unlock()

	// 1. Stream starts -> sentence_start -> Reconnecting -> stall exceeds streamIdleFuse -> must fail & exit Speaking.
	if err := ctrl.SendText("stream stall test", true); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventTTS, TTSState: "start"})
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventTTS, TTSState: "sentence_start", Text: "半句"})
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateReconnecting})

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !ctrl.Snapshot().Speaking {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap := ctrl.Snapshot()
	if snap.Speaking {
		t.Fatal("stalled stream must exit Speaking state after streamIdleFuse")
	}
	if !strings.Contains(snap.LastSendError, "中断") && !strings.Contains(snap.LastSendError, "超时") {
		t.Fatalf("expected interruption/timeout error in LastSendError, got %q", snap.LastSendError)
	}
	last := snap.Messages[len(snap.Messages)-1]
	if last.Role != "assistant" || last.Pending || !last.Failed {
		t.Fatalf("pending assistant bubble must be marked Failed after stream stall, got %+v", last)
	}
	ctrl.mu.RLock()
	tmr := ctrl.awaitTimer
	ctrl.mu.RUnlock()
	if tmr != nil {
		t.Fatal("awaitTimer must be nil after timeout")
	}

	// Subsequent EventReady must NOT resurrect speaking or the failed bubble.
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventReady, SessionID: "s-new"})
	snap = ctrl.Snapshot()
	if snap.Speaking || snap.AwaitingReply {
		t.Fatalf("EventReady must not resurrect Speaking/AwaitingReply: speaking=%v awaiting=%v", snap.Speaking, snap.AwaitingReply)
	}
	last = snap.Messages[len(snap.Messages)-1]
	if last.Pending || !last.Failed {
		t.Fatalf("EventReady must not resurrect failed bubble, got %+v", last)
	}

	// 2. Repeated sentence_start keeps renewing the stream idle timer without timing out; then stopping times out.
	// 循环按墙钟时间续期 160ms（约 2x fuse=80ms）：即使宿主机调度有抖动，只要每次续期间隔未超过 fuse 就不会超时；
	// 停止续期后在 3x fuse 的宽限内必须自动退出 Speaking 并标记气泡 Failed。
	ctrl.mu.Lock()
	ctrl.connection = wsclient.StateConnected
	ctrl.mu.Unlock()
	if err := ctrl.SendText("stream renew test", true); err != nil {
		t.Fatalf("SendText renew: %v", err)
	}
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventTTS, TTSState: "start"})
	renewEnd := time.Now().Add(160 * time.Millisecond)
	for time.Now().Before(renewEnd) {
		time.Sleep(10 * time.Millisecond)
		ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventTTS, TTSState: "sentence_start", Text: "续期"})
		snap = ctrl.Snapshot()
		if !snap.Speaking && time.Now().After(renewEnd) {
			t.Fatalf("stream timed out prematurely at %v despite active sentence_start renewals", time.Now())
		}
	}
	// 停止续期后必须在 streamIdleFuse 内自动超时并退出 Speaking（允许调度余量）。
	stoppedAt := time.Now()
	waitLimit := stoppedAt.Add(streamIdleFuse*3 + 200*time.Millisecond)
	for ctrl.Snapshot().Speaking && time.Now().Before(waitLimit) {
		time.Sleep(10 * time.Millisecond)
	}
	if time.Since(stoppedAt) < streamIdleFuse/2 {
		t.Fatalf("stream exited Speaking too early (%v after last renewal)", time.Since(stoppedAt))
	}
	snap = ctrl.Snapshot()
	if snap.Speaking {
		t.Fatal("stream must time out after sentence_start events stop")
	}
	last = snap.Messages[len(snap.Messages)-1]
	if last.Pending || !last.Failed {
		t.Fatalf("pending bubble must be marked Failed after stream stops, got %+v", last)
	}

	// 3. EventGoodbye clears speaking/awaitingReply and marks pending bubble Failed.
	if err := ctrl.SendText("goodbye test", true); err != nil {
		t.Fatalf("SendText goodbye: %v", err)
	}
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventTTS, TTSState: "start"})
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventTTS, TTSState: "sentence_start", Text: "未完"})
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventGoodbye, Text: "bye"})
	snap = ctrl.Snapshot()
	if snap.Speaking || snap.AwaitingReply {
		t.Fatalf("EventGoodbye must clear Speaking & AwaitingReply: %+v", snap)
	}
	last = snap.Messages[len(snap.Messages)-1]
	if last.Role != "assistant" || last.Pending || !last.Failed {
		t.Fatalf("EventGoodbye must mark pending bubble Failed, got %+v", last)
	}
	if snap.LastSendError == "" {
		t.Fatal("EventGoodbye during active reply must populate LastSendError")
	}
}

func TestVideoSessionOrderStartFramesStopWithoutQueueReplay(t *testing.T) {
	ctrl := NewAppController(ControllerOptions{KV: &memKV{}, DataDir: t.TempDir()})
	defer ctrl.Close()

	ft := newFakeTransport()
	ft.mode = backend.ModeCloud
	if err := ctrl.attachAndConnect(context.Background(), ft, backend.ConnectConfig{Mode: backend.ModeCloud}); err != nil {
		t.Fatalf("attachAndConnect: %v", err)
	}
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateConnected})

	// 1. Connected lifecycle: Begin -> start, SendFrame -> 1 frame, End -> stop (idempotent), post-End SendFrame ignored.
	vs := ctrl.BeginVideoSession()
	if !vs.Active() {
		t.Fatal("VideoSession should be active immediately when connected")
	}
	ft.mu.Lock()
	if len(ft.controls) != 1 || ft.controls[0] != "start" {
		ft.mu.Unlock()
		t.Fatalf("expected controls=[start], got %v", ft.controls)
	}
	ft.mu.Unlock()

	vs.SendFrame(1, 1000, []byte{0xff, 0xd8, 0x01})
	vs.End()
	vs.End() // idempotent
	vs.SendFrame(2, 2000, []byte{0xff, 0xd8, 0x02})

	ft.mu.Lock()
	if len(ft.controls) != 2 || ft.controls[0] != "start" || ft.controls[1] != "stop" {
		ft.mu.Unlock()
		t.Fatalf("expected controls=[start stop], got %v", ft.controls)
	}
	if len(ft.frames) != 1 {
		ft.mu.Unlock()
		t.Fatalf("expected 1 frame before End and 0 after, got %d", len(ft.frames))
	}
	ft.controls = nil
	ft.frames = nil
	ft.videoOrder = nil
	ft.mu.Unlock()

	// 2. Begin while Connecting -> deferred start; Connected -> auto start; Reconnecting -> paused; Connected -> re-start.
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateConnecting})
	vs2 := ctrl.BeginVideoSession()
	if vs2.Active() {
		t.Fatal("VideoSession must not be active while Connecting")
	}
	vs2.SendFrame(1, 1000, []byte{0xff, 0xd8})
	ft.mu.Lock()
	if len(ft.controls) != 0 || len(ft.frames) != 0 {
		ft.mu.Unlock()
		t.Fatalf("no start/frames should be sent while Connecting: controls=%v frames=%d", ft.controls, len(ft.frames))
	}
	ft.mu.Unlock()

	// Transition to Connected -> auto sends start, frames now pass.
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateConnected})
	if !vs2.Active() {
		t.Fatal("VideoSession should become active upon EventState(Connected)")
	}
	vs2.SendFrame(2, 2000, []byte{0xff, 0xd8})

	// Transition to Reconnecting -> becomes inactive, frames dropped; back to Connected -> re-sends start.
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateReconnecting})
	if vs2.Active() {
		t.Fatal("VideoSession should pause (inactive) during Reconnecting")
	}
	vs2.SendFrame(3, 3000, []byte{0xff, 0xd8})
	ctrl.handleRealtimeEvent(backend.RealtimeEvent{Kind: backend.EventState, State: wsclient.StateConnected})
	if !vs2.Active() {
		t.Fatal("VideoSession should re-activate upon returning to Connected")
	}
	vs2.SendFrame(4, 4000, []byte{0xff, 0xd8})
	vs2.End()

	ft.mu.Lock()
	if len(ft.controls) != 3 || ft.controls[0] != "start" || ft.controls[1] != "start" || ft.controls[2] != "stop" {
		ft.mu.Unlock()
		t.Fatalf("expected controls=[start start stop], got %v", ft.controls)
	}
	if len(ft.frames) != 2 || ft.frames[0].idx != 2 || ft.frames[1].idx != 4 {
		ft.mu.Unlock()
		t.Fatalf("expected frames [2, 4], got %+v", ft.frames)
	}
	ft.controls = nil
	ft.frames = nil
	ft.videoOrder = nil
	ft.videoFrameDelay = 50 * time.Millisecond
	ft.mu.Unlock()

	// 3. Concurrency: slow SendVideoFrame (50ms) racing with End() -> strict start, frame*, stop; zero frames after stop.
	vs3 := ctrl.BeginVideoSession()
	var stopFeed atomic.Bool
	var wg sync.WaitGroup
	for g := range 3 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 6 && !stopFeed.Load(); i++ {
				vs3.SendFrame(worker*100+i, time.Now().UnixMilli(), []byte{0xff, 0xd8})
			}
		}(g)
	}
	time.Sleep(25 * time.Millisecond)
	vs3.End()
	ft.mu.Lock()
	countAtEnd := len(ft.frames)
	ft.mu.Unlock()

	time.Sleep(100 * time.Millisecond)
	stopFeed.Store(true)
	wg.Wait()

	ft.mu.Lock()
	countAfterWait := len(ft.frames)
	order := append([]string(nil), ft.videoOrder...)
	ft.mu.Unlock()

	if countAfterWait != countAtEnd {
		t.Fatalf("frames increased after End(): atEnd=%d after100ms=%d order=%v", countAtEnd, countAfterWait, order)
	}
	if len(order) < 2 || order[0] != "start" || order[len(order)-1] != "stop" {
		t.Fatalf("expected order start, frame*, stop; got %v", order)
	}
	for i := 1; i < len(order)-1; i++ {
		if order[i] != "frame" {
			t.Fatalf("unexpected control %q inside frame sequence: %v", order[i], order)
		}
	}
}

// TestSkinStoreStaleSyncDoesNotOverrideNewerSelect 验证 B1 的请求代际：较早发出、较晚返回的
// Sync 响应不得覆盖之后的手动 Select；登出后的 ResetForAccount 使在途响应失效且回到默认皮肤。
func TestSkinStoreStaleSyncDoesNotOverrideNewerSelect(t *testing.T) {
	syncStarted := make(chan struct{}, 1)
	releaseSync := make(chan struct{})
	var syncRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/skin-config":
			if syncRequests.Add(1) == 1 {
				syncStarted <- struct{}{}
				<-releaseSync
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "ok",
				"data": map[string]any{"current": "christmas", "effective": "christmas", "skinVersion": 9},
			})
		case "/api/skin-config/selection":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "msg": "ok",
				"data": map[string]any{"current": "default", "effective": "default", "skinVersion": 10},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	kv := &memKV{}
	api := cloudapi.NewClient(srv.URL, srv.Client())
	store := NewSkinStore(api, kv)

	// 1. 发出 Sync（服务端返回 christmas）并阻塞在响应前。
	syncDone := make(chan struct{})
	go func() {
		store.Sync(context.Background())
		close(syncDone)
	}()
	<-syncStarted

	// 2. 用户在 Sync 在途时手动选择 default：Select 后到达，序号更新。
	if err := store.Select(context.Background(), stage.SkinDefault, true); err != nil {
		t.Fatalf("Select(default): %v", err)
	}
	if store.Current() != stage.SkinDefault || store.Version() != 10 {
		t.Fatalf("after Select: skin=%q ver=%d, want default/10", store.Current(), store.Version())
	}

	// 3. 放行旧 Sync 响应（christmas/9）：必须被丢弃。
	close(releaseSync)
	<-syncDone
	if store.Current() != stage.SkinDefault || store.Version() != 10 {
		t.Fatalf("stale Sync overwrote newer Select: skin=%q ver=%d, want default/10", store.Current(), store.Version())
	}
	if raw, _ := kv.GetString(storageSkinChoice); raw != string(stage.SkinDefault) {
		t.Fatalf("KV skin choice = %q, want default", raw)
	}

	// 4. 同一账号内的普通 Sync 仍可提交（无更新的 Select）。
	store.Sync(context.Background())
	if store.Current() != stage.SkinChristmas || store.Version() != 9 {
		t.Fatalf("fresh Sync should commit: skin=%q ver=%d, want christmas/9", store.Current(), store.Version())
	}

	// 5. 登出后 ResetForAccount：回到默认皮肤，且之前的登录皮肤不泄漏给下一个账号。
	var changes []stage.SkinID
	store.SetOnChange(func(sk stage.SkinID) { changes = append(changes, sk) })
	store.ResetForAccount()
	if store.Current() != stage.SkinDefault {
		t.Fatalf("after ResetForAccount skin=%q, want default", store.Current())
	}
	if len(changes) != 1 || changes[0] != stage.SkinDefault {
		t.Fatalf("ResetForAccount onChange = %v, want [default]", changes)
	}
}

// TestPersistedSessionSurvivesLateGuest401 复现真窗口里观测到的现象：guest 401 不得把持久登录态判为过期。
func TestPersistedSessionSurvivesLateGuest401(t *testing.T) {
	var release = make(chan struct{})
	hit := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/model-pricing/list" && r.Header.Get("Authorization") == "" {
			select {
			case hit <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-time.After(2 * time.Second):
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "msg": "unauthorized", "data": nil})
	}))
	defer srv.Close()

	kv := &memKV{m: map[string]string{"token": "tok-persisted"}}
	ctrl := NewAppController(ControllerOptions{KV: kv, DataDir: t.TempDir()})
	defer ctrl.Close()
	ctrl.Prefs.Update(func(p *AppPrefs) { p.ManagerBaseURL = srv.URL })

	// 清空 token 模拟「访客请求在登录前发出」：直接置空 token 后发起请求（gen 为 0）。
	ctrl.mu.Lock()
	ctrl.Auth.mu.Lock()
	tok := ctrl.Auth.token
	ctrl.Auth.token = ""
	ctrl.Auth.mu.Unlock()
	ctrl.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := ctrl.API.ModelPricingList(context.Background(), "LLM")
		done <- err
	}()
	select {
	case <-hit:
	case <-time.After(2 * time.Second):
	}
	// 请求发出（无 token）后用户恢复登录态（Simulate SetSession 或 hydrate 恢复）：
	ctrl.Auth.mu.Lock()
	ctrl.Auth.token = tok
	ctrl.Auth.mu.Unlock()
	ctrl.Auth.SetSession(&cloudapi.LoginResponse{Token: "tok-new", UserID: "9"})
	close(release)
	<-done
	if !ctrl.Auth.IsLoggedIn() {
		t.Fatal("late guest 401 must not log out the newly signed-in session")
	}
	for _, toast := range ctrl.Snapshot().Toasts {
		if strings.Contains(toast.Text, "登录已过期") {
			t.Fatalf("unexpected session-expired toast: %+v", toast)
		}
	}
	if _, ok := kv.GetString(storageLastLogout); ok {
		t.Fatalf("lastLogoutAt must not be written by a guest 401, got %q", kv.m[storageLastLogout])
	}
}
