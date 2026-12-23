package session

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func requireVoiceResponse(t *testing.T, events <-chan map[string]json.RawMessage, wantInstructions string) {
	t.Helper()
	// 语音提交后应直接创建回复，不插入 session.update 或 user item。
	event := readRealtimeEvent(t, events, omni.EventResponseCreate)
	if wantInstructions == "" {
		if _, ok := event["response"]; ok {
			t.Fatalf("unexpected instructions: %s", event["response"])
		}
		return
	}
	var response omni.ResponseRequest
	if err := json.Unmarshal(event["response"], &response); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(response, omni.ResponseRequest{Instructions: wantInstructions}) {
		t.Fatalf("unexpected value: %+v", response)
	}
}

func TestOmniVoicePersonaExcludedFromOtherTurns(t *testing.T) {
	const overridePersona = "用户覆盖人设：请自称助手零号"
	cfg := omni.DefaultQwenSessionConfig(true, "", "")
	cfg.Instructions = diaryTestBase
	session, events, conn := startFakeQwenOmniSessionWithConfig(t, OmniSessionConfig{
		Session: cfg, UserPersona: func() string { return overridePersona },
	})
	result := make(chan error, 1)
	go func() { result <- session.CreateProactiveGreetingResponse("问候指令") }()
	// 覆盖语义：问候与文字轮同样以用户覆盖设定作为 base，不出现原角色 diaryTestBase。
	// 千问方言的问候指令直接走 response.create.instructions（不再 session.update / restore）。
	requireVoiceResponse(t, events, overridePersona+"\n\n问候指令")
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "greet"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "greet", Status: "completed"}})
	waitOmniState(t, session, OmniStateReady)

	go func() {
		result <- session.createUserMessage(withDiaryContext(context.Background(), "本轮日记"),
			[]omni.ConversationContent{{Type: "input_text", Text: "你好"}})
	}()
	requireInstructionsUpdate(t, events, overridePersona+"\n\n"+diaryTestHeader+"本轮日记")
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	requireTextRequest(t, events, "你好")
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "text"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "text", Status: "completed"}})
	requireInstructionsUpdate(t, events, overridePersona)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	waitOmniState(t, session, OmniStateReady)

	// 工具续答可能运行在 eventLoop，不能等待 session.update ACK。
	if err := session.createResponse(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, events, omni.EventResponseCreate)
}

func TestOmniVoicePersonaDoesNotWaitForToolRefreshAck(t *testing.T) {
	const persona = "每句话结尾加一个喵字"
	cfg := omni.DefaultQwenSessionConfig(true, "", "")
	cfg.Instructions = diaryTestBase
	cfg.TurnDetection.CreateResponse = new(bool)
	session, events, conn := startFakeQwenOmniSessionWithConfig(t, OmniSessionConfig{
		Session: cfg, UserPersona: func() string { return persona }, TurnTimeout: 5 * time.Second,
	})
	if err := session.UpdateTools([]omni.Tool{{Type: "function", Name: "set_volume"}}); err != nil {
		t.Fatal(err)
	}
	tools := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	if !strings.Contains(string(tools["session"]), "set_volume") {
		t.Fatal("missing set_volume")
	}

	// 工具刷新尚未确认时直接创建语音回复；迟到的 ACK 不应触发额外请求。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "voice"})
	requireVoiceResponse(t, events, persona)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "voice"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "voice", Status: "completed"}})
	waitOmniState(t, session, OmniStateReady)
	assertNoQwenEvent(t, events)
}
