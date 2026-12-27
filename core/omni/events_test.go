package omni

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestDefaultSessionUpdateUsesRealtimeFields(t *testing.T) {
	payload, err := json.Marshal(SessionUpdateEvent{
		Type:    EventSessionUpdate,
		Session: DefaultSessionConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Type    string `json:"type"`
		Session struct {
			Modalities []string `json:"modalities"`
			Audio      struct {
				Input struct {
					Format AudioFormat `json:"format"`
				} `json:"input"`
				Output struct {
					Format AudioFormat `json:"format"`
				} `json:"output"`
			} `json:"audio"`
			TurnDetection struct {
				Type string `json:"type"`
			} `json:"turn_detection"`
		} `json:"session"`
	}
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != EventSessionUpdate {
		t.Fatalf("事件名 = %q", got.Type)
	}
	if len(got.Session.Modalities) != 2 || got.Session.Modalities[0] != "text" || got.Session.Modalities[1] != "audio" {
		t.Fatalf("modalities = %v", got.Session.Modalities)
	}
	if got.Session.Audio.Input.Format.Type != "audio/pcm" || got.Session.Audio.Input.Format.Rate != 16000 {
		t.Fatalf("上行格式 = %+v", got.Session.Audio.Input.Format)
	}
	if got.Session.Audio.Output.Format.Type != "audio/pcm" || got.Session.Audio.Output.Format.Rate != 24000 {
		t.Fatalf("下行格式 = %+v", got.Session.Audio.Output.Format)
	}
	if got.Session.TurnDetection.Type != "server_vad" {
		t.Fatalf("turn_detection = %+v", got.Session.TurnDetection)
	}
}

func TestDecodeServerEventIgnoresUnknownFieldsAndEvents(t *testing.T) {
	event, err := DecodeServerEvent([]byte(`{
		"type":"response.done",
		"future_field":{"ignored":true},
		"response":{"id":"resp_1","usage":{"input_tokens":3,"output_tokens":2}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	done, ok := event.(*ResponseEvent)
	if !ok {
		t.Fatalf("事件类型 = %T", event)
	}
	if done.Response.Usage == nil || done.Response.Usage.InputTokens != 3 || done.Response.Usage.OutputTokens != 2 {
		t.Fatalf("usage = %+v", done.Response.Usage)
	}
	if done.Response.Usage.InputTokenDetails != nil || done.Response.Usage.OutputTokenDetails != nil {
		t.Fatal("缺失的 token 明细不应被硬断言为存在")
	}

	unknown, err := DecodeServerEvent([]byte(`{"type":"future.event","value":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := unknown.(UnknownEvent); !ok {
		t.Fatalf("未知事件类型 = %T", unknown)
	}
}

func TestQwenDialectAndSessionConfig(t *testing.T) {
	if got := DetectDialect("wss://maas.qianwenaiapi.com/api-ws/v1/realtime", "", ""); got != DialectQwen {
		t.Fatalf("DetectDialect(qianwen) = %q", got)
	}
	if got := DetectDialect("wss://example.com/ws", "qwen3.8-omni-flash-realtime", ""); got != DialectQwen {
		t.Fatalf("DetectDialect(model=qwen) = %q", got)
	}
	if got := DetectDialect("wss://api.openai.com/v1/realtime", "gpt-4o-realtime", ""); got != DialectOpenAI {
		t.Fatalf("DetectDialect(openai) = %q", got)
	}
	if got := ResolveUpstreamURL("wss://maas.qianwenaiapi.com/api-ws/v1/realtime", "qwen3.8-omni-flash-realtime"); got != "wss://maas.qianwenaiapi.com/api-ws/v1/realtime?model=qwen3.8-omni-flash-realtime" {
		t.Fatalf("ResolveUpstreamURL = %q", got)
	}
	if got := ResolveUpstreamURL("wss://maas.qianwenaiapi.com/api-ws/v1/realtime?model=custom", "ignored"); got != "wss://maas.qianwenaiapi.com/api-ws/v1/realtime?model=custom" {
		t.Fatalf("ResolveUpstreamURL(existing model) = %q", got)
	}

	cfg := DefaultQwenSessionConfig(true, "longanlingxin", "")
	raw, err := json.Marshal(SessionUpdateEvent{Type: EventSessionUpdate, Session: cfg})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	sess := decoded["session"].(map[string]any)
	mods := sess["modalities"].([]any)
	if len(mods) != 1 || mods[0] != "text" {
		t.Fatalf("external_tts 应仅请求文本模态, got=%v", mods)
	}
	transcription := sess["input_audio_transcription"].(map[string]any)
	if transcription["model"] != "qwen3-asr-flash-realtime" {
		t.Fatalf("transcription model = %v", transcription["model"])
	}
	audioIn := sess["audio"].(map[string]any)["input"].(map[string]any)["format"].(map[string]any)
	if audioIn["type"] != "pcm" || audioIn["sample_rate"].(float64) != 16000 || audioIn["sample_format"] != "s16le" || audioIn["channel_layout"] != "mono" {
		t.Fatalf("千问输入音频格式不符合规范: %+v", audioIn)
	}
	if _, hasOutput := sess["audio"].(map[string]any)["output"]; hasOutput {
		t.Fatalf("textOnly 模式不应要求音频输出配置")
	}

	audioCfg := DefaultQwenSessionConfig(false, "longanlingxin", "")
	if audioCfg.Audio.Output == nil || audioCfg.Audio.Output.Voice != "longanlingxin" || audioCfg.Audio.Output.Format.SampleRate != 24000 {
		t.Fatalf("千问音频输出配置不符合规范: %+v", audioCfg.Audio.Output)
	}
}

func TestDecodeQwenServerEvents(t *testing.T) {
	ev, err := DecodeServerEvent([]byte(`{"type":"input_audio_buffer.committed","event_id":"e1","item_id":"item_1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if committed, ok := ev.(*InputAudioBufferCommittedEvent); !ok || committed.ItemID != "item_1" {
		t.Fatalf("committed = %#v", ev)
	}

	ev, err = DecodeServerEvent([]byte(`{"type":"conversation.item.input_audio_transcription.delta","item_id":"item_1","text":"你好","stash":"世"}`))
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := ev.(*InputTranscriptEvent); !ok || tr.Text != "你好" || tr.Stash != "世" {
		t.Fatalf("delta transcript = %#v", ev)
	}

	ev, err = DecodeServerEvent([]byte(`{"type":"conversation.item.input_audio_transcription.failed","item_id":"item_1","error":{"code":"invalid_audio","message":"bad pcm"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if failed, ok := ev.(*InputTranscriptFailedEvent); !ok || failed.Error.Code != "invalid_audio" {
		t.Fatalf("failed transcript = %#v", ev)
	}

	ev, err = DecodeServerEvent([]byte(`{"type":"response.done","response":{"id":"r1","status":"completed","usage":{"total_tokens":100,"input_tokens":60,"output_tokens":40,"plugins":{"search":{"count":1,"strategy":"agent"}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	resp := ev.(*ResponseEvent)
	if resp.Response.Usage == nil || resp.Response.Usage.Plugins == nil || resp.Response.Usage.Plugins.Search == nil || resp.Response.Usage.Plugins.Search.Count != 1 {
		t.Fatalf("search usage = %+v", resp.Response.Usage)
	}
}

func TestDecodeResponseUsagePluralAndSingularWithCachedAudio(t *testing.T) {
	// 1. 千问 Realtime 复数键名 + cached_tokens_details
	qwenRaw := []byte(`{
		"type":"response.done",
		"response":{
			"id":"resp_qwen",
			"status":"completed",
			"usage":{
				"total_tokens":2300,
				"input_tokens":1500,
				"output_tokens":800,
				"input_tokens_details":{
					"text_tokens":1000,
					"audio_tokens":500,
					"cached_tokens":600,
					"cached_tokens_details":{"text_tokens":400,"audio_tokens":200}
				},
				"output_tokens_details":{
					"text_tokens":300,
					"audio_tokens":500
				}
			}
		}
	}`)
	ev, err := DecodeServerEvent(qwenRaw)
	if err != nil {
		t.Fatal(err)
	}
	u := usageFromRealtime(ev.(*ResponseEvent).Response.Usage)
	if u.PromptTokens != 1500 || u.CompletionTokens != 800 ||
		u.InputAudioTokens != 500 || u.OutputAudioTokens != 500 ||
		u.CachedInputTokens != 400 || u.CachedAudioInputTokens != 200 {
		t.Fatalf("qwen mapped usage mismatch: %+v", u)
	}

	// 2. OpenAI / new-api Realtime 单数键名
	oaiRaw := []byte(`{
		"type":"response.done",
		"response":{
			"id":"resp_oai",
			"status":"completed",
			"usage":{
				"total_tokens":500,
				"input_tokens":300,
				"output_tokens":200,
				"input_token_details":{
					"text_tokens":180,
					"audio_tokens":120,
					"cached_tokens":90,
					"cached_tokens_details":{"text_tokens":60,"audio_tokens":30}
				},
				"output_token_details":{
					"text_tokens":50,
					"audio_tokens":150
				}
			}
		}
	}`)
	ev2, err := DecodeServerEvent(oaiRaw)
	if err != nil {
		t.Fatal(err)
	}
	u2 := usageFromRealtime(ev2.(*ResponseEvent).Response.Usage)
	if u2.PromptTokens != 300 || u2.CompletionTokens != 200 ||
		u2.InputAudioTokens != 120 || u2.OutputAudioTokens != 150 ||
		u2.CachedInputTokens != 60 || u2.CachedAudioInputTokens != 30 {
		t.Fatalf("openai mapped usage mismatch: %+v", u2)
	}
}

func TestDeleteConversationItemWireAndDeletedEvent(t *testing.T) {
	received := make(chan []byte, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		defer conn.Close()
		_, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		received <- payload
		_ = conn.WriteJSON(map[string]any{
			"type":     EventConversationItemDeleted,
			"event_id": "evt_deleted_1",
			"item_id":  "item_video_1",
		})
		// 保持连接直到客户端关闭，避免竞态触发意外 EOF。
		_, _, _ = conn.ReadMessage()
	}))
	defer srv.Close()

	client, err := Dial(context.Background(), ClientConfig{
		URL: "ws" + strings.TrimPrefix(srv.URL, "http"),
	})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()

	if err := client.DeleteConversationItem("   "); err == nil {
		t.Fatal("空 item_id 应返回错误")
	}

	if err := client.DeleteConversationItem("item_video_1"); err != nil {
		t.Fatalf("DeleteConversationItem failed: %v", err)
	}

	select {
	case raw := <-received:
		var wire map[string]any
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatalf("unmarshal wire payload: %v", err)
		}
		if wire["type"] != EventConversationItemDelete {
			t.Fatalf("type = %v, want %q", wire["type"], EventConversationItemDelete)
		}
		if wire["item_id"] != "item_video_1" {
			t.Fatalf("item_id = %v, want item_video_1", wire["item_id"])
		}
		if _, hasEventID := wire["event_id"]; hasEventID {
			t.Fatalf("delete 事件不应携带 event_id，实际=%v", wire)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待上游收到 conversation.item.delete 超时")
	}

	select {
	case ev := <-client.Events():
		deleted, ok := ev.(*ConversationItemDeletedEvent)
		if !ok {
			t.Fatalf("事件类型 = %T, want *ConversationItemDeletedEvent", ev)
		}
		if deleted.Type != EventConversationItemDeleted || deleted.EventID != "evt_deleted_1" || deleted.ItemID != "item_video_1" {
			t.Fatalf("decoded deleted event = %+v", deleted)
		}
	case err := <-client.Errors():
		t.Fatalf("客户端意外报错: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("等待 conversation.item.deleted 回执超时")
	}
}

// R-01 (2026-12-27 retest): a realtime session without an explicit session
// voice must not invent one; native audio falls back to the Qwen dialect
// default "Tina" and text-only turns omit voice entirely. External TTS
// voices (CosyVoice "longanyang") are never passed here.
func TestDefaultQwenSessionConfigEmptyVoiceFallsBackToTina(t *testing.T) {
	native := DefaultQwenSessionConfig(false, "", "")
	if native.Voice != "Tina" || native.Audio == nil || native.Audio.Output == nil || native.Audio.Output.Voice != "Tina" {
		t.Fatalf("native audio with empty voice should fall back to Tina, got %+v", native)
	}
	textOnly := DefaultQwenSessionConfig(true, "", "")
	if textOnly.Voice != "" {
		t.Fatalf("text-only session should omit voice, got %q", textOnly.Voice)
	}
	if textOnly.Audio == nil || textOnly.Audio.Output != nil {
		t.Fatalf("text-only session should not request audio output: %+v", textOnly.Audio)
	}
	explicit := DefaultQwenSessionConfig(false, "Cherry", "")
	if explicit.Voice != "Cherry" || explicit.Audio.Output.Voice != "Cherry" {
		t.Fatalf("explicit session voice lost: %+v", explicit)
	}
}
