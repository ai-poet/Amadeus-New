package session

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func expectOmniDeleteConversationItem(t *testing.T, up *fakeRealtimeUpstream, wantItemID string) {
	t.Helper()
	event := readRealtimeEvent(t, up.events, omni.EventConversationItemDelete)
	var gotItemID string
	if err := json.Unmarshal(event["item_id"], &gotItemID); err != nil {
		t.Fatalf("解码 conversation.item.delete.item_id 失败: %v", err)
	}
	if gotItemID != wantItemID {
		t.Fatalf("删除的 item_id = %q，期望 %q", gotItemID, wantItemID)
	}
	if _, hasEventID := event["event_id"]; hasEventID {
		t.Fatalf("conversation.item.delete 不应携带 event_id: %v", event)
	}
}

func currentVideoImageItemID(s *OmniSession) string {
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	return s.videoImageItemID
}

func TestOmniVideoDeletePreviousImageItemAcrossTurns(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, conn := startOmniVideoSession(t)
	session.HandleVideoControl("start")

	// 首轮带图：不发 conversation.item.delete。
	frame1 := cacheVideoTestFrame(t, session, 1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_t1"})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("首轮 speech_started 不应发送 delete，收到 %v", extra)
	}
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_t1"})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_t1"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_t1"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_t1", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)
	if got := currentVideoImageItemID(session.omniSession); got != "item_t1" {
		t.Fatalf("首轮结束后 videoImageItemID = %q，期望 item_t1", got)
	}

	// 次轮 speech_started：先删首轮 item_t1，再注入次轮新帧；次轮以 committed 返回的 item_id 覆盖记账。
	frame2 := cacheVideoTestFrame(t, session, 2)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_t2_speech"})
	expectOmniDeleteConversationItem(t, up, "item_t1")
	writeRealtimeEvent(t, conn, omni.ConversationItemDeletedEvent{
		Type:    omni.EventConversationItemDeleted,
		EventID: "evt_del_1",
		ItemID:  "item_t1",
	})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame2)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_t2_speech"})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_t2_committed"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_t2"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_t2", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)
	if got := currentVideoImageItemID(session.omniSession); got != "item_t2_committed" {
		t.Fatalf("次轮结束后 videoImageItemID = %q，期望 item_t2_committed", got)
	}

	// 第三轮 speech_started：只删次轮 item_t2_committed，不重复删 item_t1。
	frame3 := cacheVideoTestFrame(t, session, 3)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_t3"})
	expectOmniDeleteConversationItem(t, up, "item_t2_committed")
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("第三轮 speech_started 不应重复删除旧 item，额外收到 %v", extra)
	}
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame3)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_t3"})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_t3"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_t3"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_t3", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)
	if got := currentVideoImageItemID(session.omniSession); got != "item_t3" {
		t.Fatalf("第三轮结束后 videoImageItemID = %q，期望 item_t3", got)
	}
}

func TestOmniVideoNonVideoTurnDoesNotDeleteOrPollute(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	t.Run("pure_voice_turns", func(t *testing.T) {
		session, up, conn := startOmniVideoSession(t)

		// 非视频轮（没帧注入）：首轮与次轮都不应发 delete，也不污染 videoImageItemID。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_nv1"})
		waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
		appendVideoTestAudio(t, session, up)
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_nv1"})
		writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_nv1"})
		readRealtimeEvent(t, up.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_nv1"}})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_nv1", Status: "completed"}})
		waitOmniState(t, session.omniSession, OmniStateReady)

		if got := currentVideoImageItemID(session.omniSession); got != "" {
			t.Fatalf("非视频轮不应记录 videoImageItemID，实际=%q", got)
		}

		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_nv2"})
		waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
		if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
			t.Fatalf("非视频次轮不应发送任何事件，收到 %v", extra)
		}
	})

	t.Run("video_call_frameless_turn_does_not_pollute", func(t *testing.T) {
		session, up, conn := startOmniVideoSession(t)
		session.HandleVideoControl("start")

		// 第 1 轮带图 -> 记录 item_v1。
		frame1 := cacheVideoTestFrame(t, session, 1)
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_v1"})
		waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
		appendVideoTestAudio(t, session, up)
		expectOmniVideoFrame(t, up, frame1)
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_v1"})
		writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_v1"})
		readRealtimeEvent(t, up.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_v1"}})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_v1", Status: "completed"}})
		waitOmniState(t, session.omniSession, OmniStateReady)

		// 第 2 轮无帧注入：开口时删掉第 1 轮 item_v1，但本轮无图不能把 item_v2 记为带图 item。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_v2"})
		expectOmniDeleteConversationItem(t, up, "item_v1")
		waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
		appendVideoTestAudio(t, session, up)
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_v2"})
		writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_v2"})
		readRealtimeEvent(t, up.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_v2"}})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_v2", Status: "completed"}})
		waitOmniState(t, session.omniSession, OmniStateReady)

		if got := currentVideoImageItemID(session.omniSession); got != "" {
			t.Fatalf("无帧轮不应污染 videoImageItemID，实际=%q", got)
		}

		// 第 3 轮开口不应删除无图的 item_v2。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_v3"})
		waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
		if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
			t.Fatalf("上一轮无图时不应发 delete，收到 %v", extra)
		}
	})
}

func TestOmniVideoControlStopClearsVideoImageItemWithoutDeleting(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, conn := startOmniVideoSession(t)
	session.HandleVideoControl("start")

	frame1 := cacheVideoTestFrame(t, session, 1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_stop_1"})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_stop_1"})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_stop_1"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_stop_1"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_stop_1", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)
	if got := currentVideoImageItemID(session.omniSession); got != "item_stop_1" {
		t.Fatalf("期望记住 item_stop_1，实际=%q", got)
	}

	// video_control stop：只清空记账，不删除最后一轮带图 item。
	session.HandleVideoControl("stop")
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("video_control stop 不应发送 delete，收到 %v", extra)
	}
	if got := currentVideoImageItemID(session.omniSession); got != "" {
		t.Fatalf("video_control stop 后应清空 videoImageItemID，实际=%q", got)
	}

	// 停止视频通话后的普通语音轮不应误删上一通视频的最后一轮。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_after_stop"})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("stop 后的语音轮不应发送 delete，收到 %v", extra)
	}
}

func TestOmniVideoDeleteSendFailureDoesNotAffectResponse(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, conn := startOmniVideoSession(t)
	var requestErrCount atomic.Int32
	var turnEndedCount atomic.Int32
	session.omniSession.callbacks.RequestError = func(string) { requestErrCount.Add(1) }
	session.omniSession.callbacks.TurnEnded = func(TurnEnded) { turnEndedCount.Add(1) }

	var mu sync.Mutex
	var attemptedIDs []string
	session.omniSession.videoMu.Lock()
	session.omniSession.deleteConversationItem = func(_ *omni.Client, itemID string) error {
		mu.Lock()
		attemptedIDs = append(attemptedIDs, itemID)
		mu.Unlock()
		return errors.New("simulated delete write failure")
	}
	session.omniSession.videoMu.Unlock()

	session.HandleVideoControl("start")

	// 第 1 轮带图。
	frame1 := cacheVideoTestFrame(t, session, 1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_f1"})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_f1"})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_f1"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_f1"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_f1", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)

	// 第 2 轮 delete 发送失败：不得断开会话，不得报 RequestError，且新帧与后续 response 正常完成。
	frame2 := cacheVideoTestFrame(t, session, 2)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_f2"})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame2)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_f2"})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_f2"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_f2"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_f2", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)

	mu.Lock()
	gotIDs := append([]string(nil), attemptedIDs...)
	mu.Unlock()
	if len(gotIDs) != 1 || gotIDs[0] != "item_f1" {
		t.Fatalf("期望尝试删除 [item_f1]，实际=%v", gotIDs)
	}
	if got := requestErrCount.Load(); got != 0 {
		t.Fatalf("delete 发送失败不应触发 RequestError，实际=%d", got)
	}
	if got := turnEndedCount.Load(); got != 0 {
		t.Fatalf("delete 发送失败不应结束会话，实际 TurnEnded=%d", got)
	}
}

func TestOmniVideoDeleteUpstreamErrorIgnoredWithoutRequestError(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, conn := startOmniVideoSession(t)
	var requestErrCount atomic.Int32
	session.omniSession.callbacks.RequestError = func(string) { requestErrCount.Add(1) }

	session.HandleVideoControl("start")

	// 第 1 轮带图。
	frame1 := cacheVideoTestFrame(t, session, 1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_err_1"})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame1)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_err_1"})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: "item_err_1"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_e1"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_e1", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)

	// 第 2 轮触发 delete，上游返回两种常见 delete 失败错误：均不得触发 RequestError 或阻断后续回复。
	frame2 := cacheVideoTestFrame(t, session, 2)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "item_err_2"})
	expectOmniDeleteConversationItem(t, up, "item_err_1")
	writeRealtimeEvent(t, conn, omni.ErrorEvent{
		EventID: "srv_del_err_1",
		Type:    omni.EventError,
		Error: omni.ErrorDetail{
			Type:    "invalid_request_error",
			Code:    "item_delete_invalid_item_id",
			Message: "Error deleting item: the item with id 'item_err_1' does not exist.",
		},
	})
	writeRealtimeEvent(t, conn, omni.ErrorEvent{
		EventID: "srv_del_err_2",
		Type:    omni.EventError,
		Error: omni.ErrorDetail{
			Type:    "invalid_request_error",
			Code:    "invalid_request_error",
			Message: "Item item_err_1 not found",
		},
	})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame2)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_err_2"})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_e2"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_e2", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)

	// 给 eventLoop 留出处理余量并确认无 RequestError。
	time.Sleep(50 * time.Millisecond)
	if got := requestErrCount.Load(); got != 0 {
		t.Fatalf("delete 上游错误不应触发 RequestError，实际=%d", got)
	}
}
