package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

type fakeRealtimeUpstream struct {
	server    *httptest.Server
	connCh    chan *websocket.Conn
	events    chan map[string]json.RawMessage
	errs      chan error
	mu        sync.Mutex
	conn      *websocket.Conn
	closeOnce sync.Once
}

func newFakeRealtimeUpstream(t *testing.T) *fakeRealtimeUpstream {
	t.Helper()
	upstream := &fakeRealtimeUpstream{
		connCh: make(chan *websocket.Conn, 1),
		events: make(chan map[string]json.RawMessage, 64),
		errs:   make(chan error, 1),
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			upstream.errs <- err
			return
		}
		upstream.mu.Lock()
		upstream.conn = conn
		upstream.mu.Unlock()
		upstream.connCh <- conn
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var event map[string]json.RawMessage
			if err := json.Unmarshal(payload, &event); err != nil {
				upstream.errs <- err
				return
			}
			upstream.events <- event
		}
	}))
	t.Cleanup(upstream.close)
	return upstream
}

func (f *fakeRealtimeUpstream) url() string {
	return "ws" + strings.TrimPrefix(f.server.URL, "http")
}

func (f *fakeRealtimeUpstream) close() {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		if f.conn != nil {
			_ = f.conn.Close()
		}
		f.mu.Unlock()
		f.server.Close()
	})
}

func readRealtimeEvent(t *testing.T, events <-chan map[string]json.RawMessage, wantType string) map[string]json.RawMessage {
	t.Helper()
	select {
	case event := <-events:
		var eventType string
		if err := json.Unmarshal(event["type"], &eventType); err != nil {
			t.Fatal(err)
		}
		if eventType != wantType {
			t.Fatalf("上游收到事件 %q，期望 %q：%v", eventType, wantType, event)
		}
		return event
	case <-time.After(2 * time.Second):
		t.Fatalf("等待上游事件 %s 超时", wantType)
		return nil
	}
}

func writeRealtimeEvent(t *testing.T, conn *websocket.Conn, event any) {
	t.Helper()
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
		t.Fatal(err)
	}
}

func waitOmniState(t *testing.T, session *OmniSession, want OmniState) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if session.State() == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("会话状态 = %s，期望 %s", session.State(), want)
}

type omniRecording struct {
	mu       sync.Mutex
	audio    [][]byte
	text     string
	emotions []string
	usages   []omni.Usage
	ended    []TurnEnded
	audioCh  chan []byte
	usageCh  chan omni.Usage
	endedCh  chan TurnEnded
}

func newOmniRecording() *omniRecording {
	return &omniRecording{
		audioCh: make(chan []byte, 16),
		usageCh: make(chan omni.Usage, 4),
		endedCh: make(chan TurnEnded, 4),
	}
}

func (r *omniRecording) callbacks() OmniCallbacks {
	return OmniCallbacks{
		Audio: func(frame []byte) {
			r.mu.Lock()
			r.audio = append(r.audio, append([]byte(nil), frame...))
			r.mu.Unlock()
			r.audioCh <- frame
		},
		Text: func(delta string) {
			r.mu.Lock()
			r.text += delta
			r.mu.Unlock()
		},
		Emotion: func(emotion string) {
			r.mu.Lock()
			r.emotions = append(r.emotions, emotion)
			r.mu.Unlock()
		},
		Usage: func(usage omni.Usage) {
			r.mu.Lock()
			r.usages = append(r.usages, usage)
			r.mu.Unlock()
			r.usageCh <- usage
		},
		TurnEnded: func(ended TurnEnded) {
			r.mu.Lock()
			r.ended = append(r.ended, ended)
			r.mu.Unlock()
			r.endedCh <- ended
		},
	}
}

func startFakeOmniSession(t *testing.T, upstream *fakeRealtimeUpstream, callbacks OmniCallbacks) (*OmniSession, *websocket.Conn) {
	t.Helper()
	return startFakeOmniSessionWithConfig(t, upstream, callbacks, nil)
}

func startFakeOmniSessionWithConfig(t *testing.T, upstream *fakeRealtimeUpstream, callbacks OmniCallbacks, configure func(*OmniSessionConfig)) (*OmniSession, *websocket.Conn) {
	t.Helper()
	config := OmniSessionConfig{
		Upstream:    omni.ClientConfig{URL: upstream.url()},
		Session:     omni.DefaultSessionConfig(),
		TurnTimeout: 2 * time.Second,
		Callbacks:   callbacks,
	}
	if configure != nil {
		configure(&config)
	}
	session, err := NewOmniSession(config)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- session.Start(context.Background()) }()
	t.Cleanup(func() { _ = session.Close() })
	readRealtimeEvent(t, upstream.events, omni.EventSessionUpdate)
	var conn *websocket.Conn
	select {
	case conn = <-upstream.connCh:
	case err := <-upstream.errs:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("等待假上游连接超时")
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionCreated, Session: omni.DefaultSessionConfig()})
	select {
	case err := <-started:
		t.Fatalf("created acknowledged update: %v", err)
	default:
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	waitOmniState(t, session, OmniStateReady)
	return session, conn
}

func TestOmniSessionNormalTurnAudioAndUsage(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	recording := newOmniRecording()
	session, conn := startFakeOmniSession(t, upstream, recording.callbacks())

	inputPCM := make([]int16, 320)
	for index := range inputPCM {
		inputPCM[index] = int16(index*10 + 100)
	}
	if err := session.AppendAudio(testPCMBytes(inputPCM)); err != nil {
		t.Fatal(err)
	}
	appendEvent := readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferAppend)
	var encodedAudio string
	if err := json.Unmarshal(appendEvent["audio"], &encodedAudio); err != nil {
		t.Fatal(err)
	}
	decodedPCM, err := base64.StdEncoding.DecodeString(encodedAudio)
	if err != nil {
		t.Fatal(err)
	}
	if len(decodedPCM) != 640 {
		t.Fatalf("上行 PCM 字节数 = %d，期望 640（16k/20ms/mono）", len(decodedPCM))
	}
	if err := session.Commit(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferCommit)
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	if err := session.CreateResponse(); !errors.Is(err, ErrOmniResponseInProgress) {
		t.Fatalf("重复 response.create 错误 = %v", err)
	}

	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_normal"}})
	pcm24 := make([]int16, 480)
	for index := range pcm24 {
		pcm24[index] = int16(index*20 + 1000)
	}
	writeRealtimeEvent(t, conn, omni.AudioDeltaEvent{
		Type:       omni.EventResponseAudioDelta,
		ResponseID: "resp_normal",
		ItemID:     "item_normal",
		Delta:      base64.StdEncoding.EncodeToString(testPCMBytes(pcm24)),
	})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
		Type:       omni.EventResponseAudioTranscriptDelta,
		ResponseID: "resp_normal",
		ItemID:     "item_normal",
		Delta:      "开心",
	})
	writeRealtimeEvent(t, conn, map[string]any{
		"type": omni.EventResponseDone,
		"response": map[string]any{
			"id":     "resp_normal",
			"status": "completed",
			"usage": map[string]any{
				"total_tokens":  11,
				"input_tokens":  7,
				"output_tokens": 4,
				"input_tokens_details": map[string]any{
					"text_tokens": 2, "audio_tokens": 5, "cached_tokens": 1,
				},
				"output_tokens_details": map[string]any{
					"text_tokens": 1, "audio_tokens": 3,
				},
			},
		},
	})

	var downstreamPCM []byte
	select {
	case downstreamPCM = <-recording.audioCh:
	case <-time.After(2 * time.Second):
		t.Fatal("未收到下行 PCM")
	}
	if !bytes.Equal(downstreamPCM, testPCMBytes(pcm24)) {
		t.Fatalf("下行 PCM 未保留完整 24k 尾帧：%d bytes", len(downstreamPCM))
	}
	select {
	case usage := <-recording.usageCh:
		if usage.PromptTokens != 7 || usage.CompletionTokens != 4 || usage.InputAudioTokens != 5 || usage.OutputAudioTokens != 3 || usage.CachedInputTokens != 1 {
			t.Fatalf("usage = %+v", usage)
		}
		if len(usage.Raw) == 0 {
			t.Fatal("usage Raw 未保留")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 usage")
	}
	waitOmniState(t, session, OmniStateReady)
	recording.mu.Lock()
	defer recording.mu.Unlock()
	if recording.text != "开心" {
		t.Fatalf("文本增量 = %q", recording.text)
	}
	if len(recording.emotions) != 1 || recording.emotions[0] != "happy" {
		t.Fatalf("表情事件 = %v", recording.emotions)
	}
}

func TestOmniSessionInterruptCancelsAndDropsLateAudio(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var mu sync.Mutex
	var audioCount int
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	usageCh := make(chan omni.Usage, 1)
	var firstOnce sync.Once
	callbacks := OmniCallbacks{
		Audio: func([]byte) {
			mu.Lock()
			audioCount++
			mu.Unlock()
			firstOnce.Do(func() { close(firstStarted) })
			<-releaseFirst
		},
		Usage: func(usage omni.Usage) { usageCh <- usage },
	}
	session, conn := startFakeOmniSession(t, upstream, callbacks)
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_interrupt"}})
	pcm24 := testPCMBytes(make([]int16, 1440))
	sendAudio := func() {
		writeRealtimeEvent(t, conn, omni.AudioDeltaEvent{
			Type: omni.EventResponseAudioDelta, ResponseID: "resp_interrupt",
			Delta: base64.StdEncoding.EncodeToString(pcm24),
		})
	}
	sendAudio()
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("首帧音频未进入回调")
	}
	sendAudio()
	interruptDone := make(chan error, 1)
	go func() { interruptDone <- session.Interrupt() }()
	// Observe invalidation before releasing the writer; launching a goroutine is not a barrier.
	waitOmniState(t, session, OmniStateInterrupted)
	close(releaseFirst)
	if err := <-interruptDone; err != nil {
		t.Fatal(err)
	}
	cancel := readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	var responseID string
	if err := json.Unmarshal(cancel["response_id"], &responseID); err != nil {
		t.Fatal(err)
	}
	if responseID != "resp_interrupt" {
		t.Fatalf("cancel response_id = %q", responseID)
	}
	waitOmniState(t, session, OmniStateInterrupted)

	sendAudio() // 旧 response 晚到的 delta 必须被丢弃。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_interrupt", Usage: &omni.ResponseUsage{InputTokens: 1, OutputTokens: 1}},
	})
	select {
	case usage := <-usageCh:
		if usage.TotalTokens != 2 {
			t.Fatalf("打断后的 usage = %+v", usage)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("打断后未采集旧 response 的 usage")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if audioCount != 1 {
		t.Fatalf("cancel 后仍下发音频，总回调数 = %d，期望 1", audioCount)
	}
}

func TestOmniSessionUpstream500EndsTurnWithinThreeSeconds(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		http.Error(writer, "upstream unavailable", http.StatusInternalServerError)
	}))
	defer server.Close()
	endedCh := make(chan TurnEnded, 2)
	session, err := NewOmniSession(OmniSessionConfig{
		Upstream: omni.ClientConfig{
			URL:   "ws" + strings.TrimPrefix(server.URL, "http"),
			Retry: &omni.DialRetryPolicy{Sleep: func(context.Context, time.Duration) error { return nil }},
		},
		Callbacks: OmniCallbacks{TurnEnded: func(ended TurnEnded) { endedCh <- ended }},
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := session.Start(context.Background()); err == nil {
		t.Fatal("HTTP 500 握手应失败")
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("HTTP 500 握手次数 = %d，期望 3", got)
	}
	select {
	case ended := <-endedCh:
		if ended.Reason != TurnEndedUpstreamError || ended.Err == nil {
			t.Fatalf("TurnEnded = %+v", ended)
		}
		if !strings.Contains(ended.Err.Error(), "500") {
			t.Fatalf("错误未包含 HTTP 500：%v", ended.Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP 500 未在 3 秒内回调 TurnEnded")
	}
	if elapsed := time.Since(started); elapsed >= 3*time.Second {
		t.Fatalf("结束本轮耗时 %s", elapsed)
	}
	if session.State() != OmniStateClosed {
		t.Fatalf("状态 = %s", session.State())
	}
	select {
	case duplicate := <-endedCh:
		t.Fatalf("重复 TurnEnded：%+v", duplicate)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestOmniSessionUpstreamTimeoutEndsTurnWithinThreeSeconds(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	endedCh := make(chan TurnEnded, 1)
	session, err := NewOmniSession(OmniSessionConfig{
		Upstream:         omni.ClientConfig{URL: upstream.url()},
		HandshakeTimeout: 50 * time.Millisecond,
		Callbacks:        OmniCallbacks{TurnEnded: func(ended TurnEnded) { endedCh <- ended }},
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := session.Start(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	defer session.Close()
	readRealtimeEvent(t, upstream.events, omni.EventSessionUpdate)
	select {
	case ended := <-endedCh:
		if ended.Reason != TurnEndedUpstreamTimeout || !errors.Is(ended.Err, context.DeadlineExceeded) {
			t.Fatalf("TurnEnded = %+v", ended)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("上游超时未在 3 秒内结束本轮")
	}
	if elapsed := time.Since(started); elapsed >= 3*time.Second {
		t.Fatalf("超时结束耗时 %s", elapsed)
	}
}

func TestOmniSessionToolCallReturnsOutputAndContinues(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{}, func(config *OmniSessionConfig) {
		config.ToolExecutor = func(_ context.Context, name, arguments string) (string, error) {
			if name != "get_time" || arguments != `{"timezone":"UTC"}` {
				t.Fatalf("工具参数 = %s %s", name, arguments)
			}
			return `{"time":"12:00"}`, nil
		}
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_tool"}})
	writeRealtimeEvent(t, conn, omni.FunctionCallArgumentsDoneEvent{
		Type: omni.EventResponseFunctionCallArgsDone, ResponseID: "resp_tool",
		CallID: "call_time", Name: "get_time", Arguments: `{"timezone":"UTC"}`,
	})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_tool", Status: "completed"},
	})

	outputEvent := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(outputEvent["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Type != "function_call_output" || item.CallID != "call_time" || item.Output != `{"time":"12:00"}` {
		t.Fatalf("function_call_output = %+v", item)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	waitOmniState(t, session, OmniStateThinking)
}

func TestOmniSessionCreateUserMessageSendsOfficialItemBeforeResponse(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	session, _ := startFakeOmniSession(t, upstream, OmniCallbacks{})

	content := []omni.ConversationContent{
		{Type: "input_text", Text: "描述图片"},
		{Type: "input_image", ImageURL: "data:image/png;base64,AA=="},
	}
	if err := session.CreateUserMessage(content); err != nil {
		t.Fatal(err)
	}
	itemEvent := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(itemEvent["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Type != "message" || item.Role != "user" || len(item.Content) != 2 || item.Content[1].ImageURL == "" {
		t.Fatalf("用户消息事件 = %+v", item)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func TestOmniSessionAudioFramesWaitForVADBeforeInterrupting(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	recording := newOmniRecording()
	session, conn := startFakeOmniSession(t, upstream, recording.callbacks())
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "speaking"}})
	writeRealtimeEvent(t, conn, omni.AudioDeltaEvent{
		Type: omni.EventResponseAudioDelta, ResponseID: "speaking",
		Delta: base64.StdEncoding.EncodeToString(make([]byte, 2880)),
	})
	select {
	case <-recording.audioCh:
	case <-time.After(time.Second):
		t.Fatal("assistant did not start speaking")
	}
	for _, level := range []int16{0, 0, 200, -200} {
		pcm := make([]int16, 320)
		for i := range pcm {
			pcm[i] = level
		}
		if err := session.AppendAudio(testPCMBytes(pcm)); err != nil {
			t.Fatal(err)
		}
		readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferAppend)
		if session.State() != OmniStateAssistantSpeaking {
			t.Fatal("an audio frame changed the assistant speaking state")
		}
	}
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
}

func TestOmniNegotiatedPCMInput(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	s, _ := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{}, func(c *OmniSessionConfig) { c.InputFormat.Format = "pcm" })
	if err := s.AppendAudio([]byte{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	ev := readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferAppend)
	if string(ev["audio"]) != `"AQIDBA=="` {
		t.Fatal(ev)
	}
	format := omniNativeFormat()
	format.SampleRate = 24000
	if _, err := normalizeOmniInput(format); err == nil {
		t.Fatal("accepted incompatible input")
	}
}

func TestOmniManualInputStopIsCommitBoundary(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	s, _ := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{}, func(cfg *OmniSessionConfig) {
		automatic := false
		cfg.Session.TurnDetection.CreateResponse = &automatic
	})
	if err := s.startInput("smart_turn"); err == nil {
		t.Fatal("smart_turn silently downgraded")
	}
	if err := s.startInput("manual"); err != nil {
		t.Fatal(err)
	}
	update := readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	if !strings.Contains(string(update["session"]), "\"turn_detection\":null") {
		t.Fatal(update)
	}
	packet := []byte{0xf8, 0xff, 0xfe, 0}
	if err := s.AppendAudio(packet); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferAppend)
	vad := &omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped}
	s.handleEvent(vad)
	if err := s.stopInput(); err != nil {
		t.Fatal(err)
	}
	s.handleEvent(vad)
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferCommit)
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	if err := s.AppendAudio(nil); err != nil {
		t.Fatal(err)
	}
	if err := s.startInput("manual"); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendAudio(packet); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferAppend)
}

func TestOmniRequestErrorAndFailedDoneKeepSession(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	rec := newOmniRecording()
	cb := rec.callbacks()
	errs := make(chan string, 2)
	cb.RequestError = func(code string) { errs <- code }
	s, conn := startFakeOmniSession(t, up, cb)
	writeRealtimeEvent(t, conn, omni.ErrorEvent{Type: omni.EventError, Error: omni.ErrorDetail{Type: "invalid_request_error", Code: "invalid_commit"}})
	select {
	case code := <-errs:
		if code != "invalid_commit" {
			t.Fatal(code)
		}
	case <-time.After(time.Second):
		t.Fatal("missing request error")
	}
	if err := s.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "failed"}})
	writeRealtimeEvent(t, conn, omni.AudioDeltaEvent{Type: omni.EventResponseAudioDelta, ResponseID: "failed", Delta: base64.StdEncoding.EncodeToString(make([]byte, 48))})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "failed", Status: "failed", Usage: &omni.ResponseUsage{InputTokens: 2}}})
	select {
	case <-rec.usageCh:
	case <-time.After(time.Second):
		t.Fatal("usage lost")
	}
	waitOmniState(t, s, OmniStateReady)
	select {
	case <-rec.audioCh:
		t.Fatal("failed response flushed audio")
	default:
	}
	if err := s.CreateResponse(); err != nil {
		t.Fatal(err)
	}
}

// R-01 (2026-12-27 retest): the UI red bar must carry the upstream message,
// not just the normalized "request_error" code. The upstream error event goes
// out through the UpstreamError callback with code + message, and the turn
// ends with the same summary as its error.
func TestOmniUpstreamErrorReportsMessageToCaller(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	rec := newOmniRecording()
	cb := rec.callbacks()
	summaries := make(chan string, 2)
	cb.UpstreamError = func(summary string) { summaries <- summary }
	_, conn := startFakeOmniSession(t, up, cb)
	writeRealtimeEvent(t, conn, omni.ErrorEvent{Type: omni.EventError, Error: omni.ErrorDetail{
		Type:    "request_error",
		Code:    "INVALID_PARAMETER",
		Message: "<400> InternalError.Algo.InvalidParameter: Voice 'longanyang' is not supported.",
		Param:   "session.voice",
	}})
	want := "omni: upstream error: request_error (<400> InternalError.Algo.InvalidParameter: Voice 'longanyang' is not supported.; param=session.voice)"
	select {
	case got := <-summaries:
		if got != want {
			t.Fatalf("UpstreamError summary = %q, want %q", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("missing UpstreamError summary")
	}
	select {
	case ended := <-rec.endedCh:
		if ended.Reason != TurnEndedUpstreamError || ended.Err == nil || ended.Err.Error() != want {
			t.Fatalf("TurnEnded = %+v, want upstream error %q", ended, want)
		}
	case <-time.After(time.Second):
		t.Fatal("missing TurnEnded")
	}
}

// invalid_request_error that hits no pending create (e.g. a rejected
// session.update) is surfaced the same way: with the upstream message.
func TestOmniInvalidRequestErrorReportsUpstreamMessage(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	rec := newOmniRecording()
	cb := rec.callbacks()
	summaries := make(chan string, 2)
	cb.UpstreamError = func(summary string) { summaries <- summary }
	_, conn := startFakeOmniSession(t, up, cb)
	writeRealtimeEvent(t, conn, omni.ErrorEvent{Type: omni.EventError, Error: omni.ErrorDetail{
		Type:    "invalid_request_error",
		Code:    "invalid_value",
		Message: "session.voice must be one of Tina, Cherry",
		Param:   "session.voice",
	}})
	select {
	case got := <-summaries:
		if want := "omni: upstream error: invalid_value (session.voice must be one of Tina, Cherry; param=session.voice)"; got != want {
			t.Fatalf("UpstreamError summary = %q, want %q", got, want)
		}
	case <-time.After(time.Second):
		t.Fatal("missing UpstreamError summary")
	}
}

func testPCMBytes(samples []int16) []byte {
	buf := make([]byte, len(samples)*2)
	for offset, sample := range samples {
		binary.LittleEndian.PutUint16(buf[offset*2:], uint16(sample))
	}
	return buf
}
