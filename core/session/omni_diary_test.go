package session

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

const diaryTestBase = "你是原角色，对话者是冈部"
const diaryTestHeader = "以下是用户个性化信息与补充上下文（system 级，并非用户发言）：\n"

func requireInstructionsUpdate(t *testing.T, events <-chan map[string]json.RawMessage, want string) {
	t.Helper()
	update := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	var session map[string]string
	if err := json.Unmarshal(update["session"], &session); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(session, map[string]string{"instructions": want}) {
		t.Fatalf("unexpected value: %+v", session)
	}
}

func requireTextRequest(t *testing.T, events <-chan map[string]json.RawMessage, text string) {
	t.Helper()
	event := readRealtimeEvent(t, events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(event["item"], &item); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(item.Role, "user") {
		t.Fatalf("unexpected value: %+v", item.Role)
	}
	if !reflect.DeepEqual(item.Content, []omni.ConversationContent{{Type: "input_text", Text: text}}) {
		t.Fatalf("unexpected value: %+v", item.Content)
	}
	readRealtimeEvent(t, events, omni.EventResponseCreate)
}

func TestOmniDiaryInterruptedThenPlainText(t *testing.T) {
	up, session := startQwenGreetingTestSession(t, diaryTestBase)
	s := &ChatSession{omniSession: session}
	if err := s.SendText(withDiaryContext(context.Background(), "旧日记"), "第一句", false); err != nil {
		t.Fatal(err)
	}
	requireInstructionsUpdate(t, up.events, diaryTestBase+"\n\n"+diaryTestHeader+"旧日记")
	requireTextRequest(t, up.events, "第一句")
	up.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "old"}})
	waitOmniActiveResponse(t, session, "old")
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventResponseCancel)
	requireInstructionsUpdate(t, up.events, diaryTestBase)

	// 上一轮没有返回 done；无日记的新轮不应额外更新 instructions。
	if err := s.SendText(context.Background(), "第二句", false); err != nil {
		t.Fatal(err)
	}
	requireTextRequest(t, up.events, "第二句")
	up.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "plain"}})
	up.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "plain", Status: "completed"}})
	waitOmniState(t, session, OmniStateReady)
	assertNoQwenEvent(t, up.events)
}

func TestOmniDiarySurvivesLateGreetingDone(t *testing.T) {
	up, session := startQwenGreetingTestSession(t, diaryTestBase)
	if err := session.CreateProactiveGreetingResponse("问候指令"); err != nil {
		t.Fatal(err)
	}
	// 千问方言：问候指令走 response.create.instructions，不再有 session.update 与 restore。
	requireVoiceResponse(t, up.events, diaryTestBase+"\n\n问候指令")
	up.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "greet"}})
	waitOmniActiveResponse(t, session, "greet")
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventResponseCancel)

	s := &ChatSession{omniSession: session}
	if err := s.SendText(withDiaryContext(context.Background(), "新日记"), "你好", false); err != nil {
		t.Fatal(err)
	}
	requireInstructionsUpdate(t, up.events, diaryTestBase+"\n\n"+diaryTestHeader+"新日记")
	requireTextRequest(t, up.events, "你好")
	up.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "greet", Status: "cancelled"}})
	up.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "new"}})
	waitOmniActiveResponse(t, session, "new")
	if err := session.CreateProactiveGreetingResponse("重复问候"); !errors.Is(err, ErrOmniResponseInProgress) {
		t.Fatalf("greeting error = %v", err)
	}
	assertNoQwenEvent(t, up.events)
	up.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "new", Status: "failed"}})
	requireInstructionsUpdate(t, up.events, diaryTestBase)
}

func TestOmniDiaryRejectedFallsBackToPlainText(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(true, "", "")
	cfg.Instructions = diaryTestBase
	session, events, conn := startFakeQwenOmniSession(t, cfg)
	s := &ChatSession{omniSession: session}
	result := make(chan error, 1)
	go func() { result <- s.SendText(withDiaryContext(context.Background(), "日记"), "继续", false) }()
	requireInstructionsUpdate(t, events, diaryTestBase+"\n\n"+diaryTestHeader+"日记")
	writeRealtimeEvent(t, conn, omni.ErrorEvent{Type: omni.EventError, Error: omni.ErrorDetail{
		Type: "invalid_request_error", Code: "session_update_rejected", Param: "session.instructions",
	}})
	requireInstructionsUpdate(t, events, diaryTestBase)
	requireTextRequest(t, events, "继续")
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestOmniDiaryTimeoutLateAckDoesNotReleaseNextTurn(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	session, conn := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{}, func(cfg *OmniSessionConfig) {
		cfg.Session.Instructions = diaryTestBase
		cfg.TurnTimeout = time.Second
	})
	s := &ChatSession{omniSession: session}
	send := func(diary string) <-chan error {
		result := make(chan error, 1)
		go func() { result <- s.SendText(withDiaryContext(context.Background(), diary), "你好", false) }()
		return result
	}
	first := send("第一轮")
	requireInstructionsUpdate(t, up.events, diaryTestBase+"\n\n"+diaryTestHeader+"第一轮")
	// 不给 ACK：超时后应先恢复基线，再发送原文，不把日记降级为 user 消息。
	requireInstructionsUpdate(t, up.events, diaryTestBase)
	requireTextRequest(t, up.events, "你好")
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "first"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "first", Status: "completed"}})
	waitOmniState(t, session, OmniStateReady)

	second := send("第二轮")
	requireInstructionsUpdate(t, up.events, diaryTestBase+"\n\n"+diaryTestHeader+"第二轮")
	// 前两个 ACK 属于上一轮的追加和恢复，不能放行本轮用户消息。
	for range 2 {
		writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	}
	assertNoRealtimeEvent(t, up.events, 50*time.Millisecond)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	requireTextRequest(t, up.events, "你好")
	if err := <-second; err != nil {
		t.Fatal(err)
	}
}
