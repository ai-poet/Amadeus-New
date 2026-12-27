package session

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

type recordingExternalTTS struct {
	mu          sync.Mutex
	appends     []string
	flushed     []string
	interrupted int
	flushCh     chan string
}

func (r *recordingExternalTTS) AppendText(_ context.Context, _ string, delta string) error {
	r.mu.Lock()
	r.appends = append(r.appends, delta)
	r.mu.Unlock()
	return nil
}

func (r *recordingExternalTTS) Flush(_ context.Context, responseID string) error {
	r.mu.Lock()
	r.flushed = append(r.flushed, responseID)
	r.mu.Unlock()
	select {
	case r.flushCh <- responseID:
	default:
	}
	return nil
}

func (r *recordingExternalTTS) Interrupt() {
	r.mu.Lock()
	r.interrupted++
	r.mu.Unlock()
}

func TestOmniSessionQwenExternalTTSHandshakeAndManualTurn(t *testing.T) {
	var gotModelQuery string
	var gotOpenAIBeta string
	var gotAuth string
	events := make(chan map[string]json.RawMessage, 32)
	connCh := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotModelQuery = r.URL.Query().Get("model")
		gotOpenAIBeta = r.Header.Get("OpenAI-Beta")
		gotAuth = r.Header.Get("Authorization")
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connCh <- conn
		// 千问建连后先发 session.created
		_ = conn.WriteJSON(map[string]any{
			"type":    omni.EventSessionCreated,
			"session": map[string]any{"id": "sess_qwen_1"},
		})
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var ev map[string]json.RawMessage
			if json.Unmarshal(payload, &ev) == nil {
				events <- ev
			}
		}
	}))
	defer srv.Close()

	extTTS := &recordingExternalTTS{flushCh: make(chan string, 2)}
	var sttTexts []string
	var assistantTexts []string
	var usageCh = make(chan omni.Usage, 1)

	cfg := omni.DefaultQwenSessionConfig(true, "longanlingxin", "")
	session, err := NewOmniSession(OmniSessionConfig{
		Upstream: omni.ClientConfig{
			URL:     "ws" + strings.TrimPrefix(srv.URL, "http") + "/api-ws/v1/realtime",
			Model:   "qwen3.8-omni-flash-realtime",
			Dialect: omni.DialectQwen,
			APIKey:  "sk-test-qwen",
		},
		Session:          cfg,
		TTSMode:          OmniTTSModeExternalTTS,
		ExternalTTS:      extTTS,
		InputFormat:      AudioFormat{Format: "pcm", SampleRate: 16000, Channels: 1},
		HandshakeTimeout: 2 * time.Second,
		TurnTimeout:      5 * time.Second,
		Callbacks: OmniCallbacks{
			InputTranscript:     func(text string) { sttTexts = append(sttTexts, text) },
			AssistantTranscript: func(text string) { assistantTexts = append(assistantTexts, text) },
			Usage:               func(u omni.Usage) { usageCh <- u },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	startErrCh := make(chan error, 1)
	go func() {
		startErrCh <- session.Start(context.Background())
	}()

	var conn *websocket.Conn
	select {
	case conn = <-connCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待上游建连超时")
	}

	// 验证收到千问规范的 session.update 后返回 session.updated
	updateEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	var sessPayload map[string]any
	if err := json.Unmarshal(updateEv["session"], &sessPayload); err != nil {
		t.Fatal(err)
	}
	if mods := sessPayload["modalities"].([]any); len(mods) != 1 || mods[0] != "text" {
		t.Fatalf("external_tts modalities = %v", mods)
	}
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_qwen_1"}})

	if err := <-startErrCh; err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	if gotModelQuery != "qwen3.8-omni-flash-realtime" {
		t.Fatalf("query model = %q", gotModelQuery)
	}
	if gotOpenAIBeta != "" {
		t.Fatalf("千问方言不应发送 OpenAI-Beta 头, got=%q", gotOpenAIBeta)
	}
	if gotAuth != "Bearer sk-test-qwen" {
		t.Fatalf("Authorization = %q", gotAuth)
	}

	// 切换 Manual 模式：应只发送顶层 turn_detection: null，不发 audio.input.turn_detection
	if err := session.startInput("manual"); err != nil {
		t.Fatal(err)
	}
	tdEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	var tdSess map[string]any
	if err := json.Unmarshal(tdEv["session"], &tdSess); err != nil {
		t.Fatal(err)
	}
	if _, hasAudio := tdSess["audio"]; hasAudio {
		t.Fatalf("千问切 manual 时不应发送 audio.input.turn_detection: %+v", tdSess)
	}

	// 发送 PCM16 并停录触发 commit + response.create
	pcm := make([]byte, 3200)
	if err := session.AppendAudio(pcm); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, events, omni.EventInputAudioBufferAppend)
	if err := session.stopInput(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, events, omni.EventInputAudioBufferCommit)
	readRealtimeEvent(t, events, omni.EventResponseCreate)

	// 服务端回复事件：delta 转写不应触发 STT，completed 触发一次 STT，text.delta 驱动外部 TTS
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventInputAudioBufferCommitted, "item_id": "u1"})
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventInputTranscriptDelta, "item_id": "u1", "text": "一加", "stash": "一"})
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventInputTranscriptCompleted, "item_id": "u1", "transcript": "一加一等于几"})
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventResponseCreated, "response": map[string]any{"id": "resp_qwen_1"}})
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventResponseTextDelta, "response_id": "resp_qwen_1", "item_id": "a1", "delta": "一加一"})
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventResponseTextDelta, "response_id": "resp_qwen_1", "item_id": "a1", "delta": "等于二。"})
	writeRealtimeEvent(t, conn, map[string]any{
		"type": omni.EventResponseDone,
		"response": map[string]any{
			"id":     "resp_qwen_1",
			"status": "completed",
			"usage": map[string]any{
				"total_tokens":  30,
				"input_tokens":  20,
				"output_tokens": 10,
			},
		},
	})

	select {
	case flushedID := <-extTTS.flushCh:
		if flushedID != "resp_qwen_1" {
			t.Fatalf("flushed responseID = %q", flushedID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 external TTS Flush 超时")
	}
	select {
	case u := <-usageCh:
		if u.TotalTokens != 30 || u.PromptTokens != 20 || u.CompletionTokens != 10 {
			t.Fatalf("usage = %+v", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 usage 回调超时")
	}

	extTTS.mu.Lock()
	gotText := strings.Join(extTTS.appends, "")
	extTTS.mu.Unlock()
	if gotText != "一加一等于二。" {
		t.Fatalf("external TTS 收到文本 = %q", gotText)
	}
	if len(sttTexts) != 1 || sttTexts[0] != "一加一等于几" {
		t.Fatalf("STT 文本 = %v", sttTexts)
	}
	if len(assistantTexts) != 1 || assistantTexts[0] != "一加一等于二。" {
		t.Fatalf("助手历史文本 = %v", assistantTexts)
	}
}

// R-01: the qwen session config that appserver assembles for a fresh
// realtime_qwen profile (text-only modalities + the public longanyang voice
// pair -> cosyvoice-v3-flash external TTS) must handshake like the cyber-spirit
// reference and drive a text turn to a transcript. Guards against regressions in
// the fields that differ between the legacy config.json path and a Provider.
func TestQwenProfileTextTurnEndToEnd(t *testing.T) {
	var gotUpdate map[string]any
	events := make(chan map[string]json.RawMessage, 32)
	connCh := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("model") != "qwen3.8-omni-flash-realtime" {
			http.Error(w, "bad model", http.StatusBadRequest)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connCh <- conn
		// Qwen sends session.created first; the client answers with session.update.
		_ = conn.WriteJSON(map[string]any{"type": omni.EventSessionCreated, "session": map[string]any{"id": "sess_profile"}})
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var ev map[string]json.RawMessage
			if json.Unmarshal(payload, &ev) == nil {
				events <- ev
			}
		}
	}))
	defer srv.Close()

	// Build the session config exactly like startOmniSession does for a
	// realtime_qwen Provider with external (qwen_audio) TTS.
	sc := omni.DefaultQwenSessionConfig(true, "longanyang", "")
	sc.TurnDetection = qwenTurnDetectionForConfig(map[string]any{"threshold": "0.5", "prefix_padding_ms": "300", "silence_duration_ms": "800"})
	sc.Instructions = "你是牧濑红莉栖，聪明理性，偶尔会傲娇或开个玩笑。用中文简短自然地回应。"

	extTTS := &recordingExternalTTS{flushCh: make(chan string, 2)}
	var assistantTexts []string
	sess, err := NewOmniSession(OmniSessionConfig{
		Upstream: omni.ClientConfig{
			URL:     "ws" + strings.TrimPrefix(srv.URL, "http") + "/api-ws/v1/realtime",
			Model:   "qwen3.8-omni-flash-realtime",
			Dialect: omni.DialectQwen,
			APIKey:  "sk-ws-test-key",
		},
		Session:          sc,
		TTSMode:          OmniTTSModeExternalTTS,
		ExternalTTS:      extTTS,
		InputFormat:      AudioFormat{Format: "pcm", SampleRate: 16000, Channels: 1},
		HandshakeTimeout: 2 * time.Second,
		TurnTimeout:      5 * time.Second,
		Callbacks: OmniCallbacks{
			AssistantTranscript: func(text string) { assistantTexts = append(assistantTexts, text) },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	startErr := make(chan error, 1)
	go func() { startErr <- sess.Start(context.Background()) }()

	var conn *websocket.Conn
	select {
	case conn = <-connCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待上游建连超时")
	}
	upd := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	if err := json.Unmarshal(upd["session"], &gotUpdate); err != nil {
		t.Fatal(err)
	}
	mods := gotUpdate["modalities"].([]any)
	if len(mods) != 1 || mods[0] != "text" {
		t.Fatalf("modalities = %v, want [text]", mods)
	}
	td := gotUpdate["turn_detection"].(map[string]any)
	if td["type"] != "server_vad" || td["create_response"] != false {
		t.Fatalf("turn_detection = %v", td)
	}
	if gotUpdate["input_audio_transcription"].(map[string]any)["model"] != "qwen3-asr-flash-realtime" {
		t.Fatalf("transcription = %v", gotUpdate["input_audio_transcription"])
	}
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_profile"}})
	if err := <-startErr; err != nil {
		t.Fatalf("Start: %v", err)
	}

	// A text turn: conversation.item.create + response.create, then the model
	// answers with text deltas and response.done.
	if err := sess.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "hello who are you"}}); err != nil {
		t.Fatalf("CreateUserMessage: %v", err)
	}
	itemEv := readRealtimeEvent(t, events, omni.EventConversationItemCreate)
	if !strings.Contains(string(itemEv["item"]), "hello who are you") {
		t.Fatalf("item = %s", itemEv["item"])
	}
	readRealtimeEvent(t, events, omni.EventResponseCreate)

	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventResponseCreated, "response": map[string]any{"id": "resp_1"}})
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventResponseTextDelta, "response_id": "resp_1", "item_id": "a1", "delta": "我是牧濑红莉栖。"})
	writeRealtimeEvent(t, conn, map[string]any{
		"type":     omni.EventResponseDone,
		"response": map[string]any{"id": "resp_1", "status": "completed"},
	})
	select {
	case id := <-extTTS.flushCh:
		if id != "resp_1" {
			t.Fatalf("flushed responseID = %q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 external TTS Flush 超时")
	}
	if len(assistantTexts) != 1 || assistantTexts[0] != "我是牧濑红莉栖。" {
		t.Fatalf("assistant texts = %v", assistantTexts)
	}
}
