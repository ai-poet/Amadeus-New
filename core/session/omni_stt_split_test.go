package session

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func assertNoRealtimeEvent(t *testing.T, events <-chan map[string]json.RawMessage, wait time.Duration) {
	t.Helper()
	select {
	case ev := <-events:
		t.Fatalf("等待窗口内收到非预期上游事件: type=%s raw=%v", string(ev["type"]), ev)
	case <-time.After(wait):
	}
}

func waitOmniCondition(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("等待条件超时: %s", desc)
}

func waitOmniActiveResponse(t *testing.T, session *OmniSession, responseID string) {
	t.Helper()
	waitOmniCondition(t, fmt.Sprintf("response_id=%s 激活（当前状态=%s）", responseID, session.State()), func() bool {
		return session.acceptsActiveResponse(responseID)
	})
}

func readRealtimeEventID(t *testing.T, ev map[string]json.RawMessage) string {
	t.Helper()
	var eventID string
	if err := json.Unmarshal(ev["event_id"], &eventID); err != nil || eventID == "" {
		t.Fatalf("事件缺少 event_id: %v err=%v", ev, err)
	}
	return eventID
}

func startFakeOmniVADSession(t *testing.T, upstream *fakeRealtimeUpstream, callbacks OmniCallbacks, configure func(*OmniSessionConfig)) (*OmniSession, *websocket.Conn) {
	t.Helper()
	return startFakeOmniSessionWithConfig(t, upstream, callbacks, func(config *OmniSessionConfig) {
		autoCreate := false
		config.Session.TurnDetection.CreateResponse = &autoCreate
		if configure != nil {
			configure(config)
		}
	})
}

// 相同 item_id 去重，不同 item_id 保留一轮待回复意图。
func TestOmniSTTSplitItemIDDedupAndDistinctItemIDFollowUp(t *testing.T) {
	t.Run("distinct_item_id_before_created_triggers_followup", func(t *testing.T) {
		upstream := newFakeRealtimeUpstream(t)
		var mu sync.Mutex
		var assistantTranscripts []string

		session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
			AssistantTranscript: func(text string) {
				mu.Lock()
				assistantTranscripts = append(assistantTranscripts, text)
				mu.Unlock()
			},
		}, nil)

		// 1. item_1 发出 response.create #1。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_item_1"})
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)

		// 2. 在 #1 response.created 到达前，收到不同 ItemID 的 speech_stopped(u_item_2)。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_item_2"})
		waitOmniCondition(t, "u_item_2 设置新 vadResponsePending", func() bool {
			session.mu.RLock()
			defer session.mu.RUnlock()
			return session.vadResponsePending
		})

		// 3. #1 response.created 到达：不得清掉 u_item_2 的新意图。
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_item_1"}})
		waitOmniActiveResponse(t, session, "resp_item_1")
		session.mu.RLock()
		stillPending := session.vadResponsePending
		session.mu.RUnlock()
		if !stillPending {
			t.Fatal("#1 response.created 误清了不同 ItemID 的新排队意图")
		}

		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
			Type:       omni.EventResponseTextDelta,
			ResponseID: "resp_item_1",
			ItemID:     "item_r1",
			Delta:      "第一段回复。",
		})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_item_1", Status: "completed"},
		})

		// 4. #1 done 后必须自动补发 #2。
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_item_2"}})
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
			Type:       omni.EventResponseTextDelta,
			ResponseID: "resp_item_2",
			ItemID:     "item_r2",
			Delta:      "第二段补发回复。",
		})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_item_2", Status: "completed"},
		})

		waitAssistantTranscripts(t, &mu, &assistantTranscripts, "第一段回复。", "第二段补发回复。")
		waitOmniState(t, session, OmniStateReady)
		assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)
	})

	t.Run("same_item_id_before_created_is_idempotent", func(t *testing.T) {
		upstream := newFakeRealtimeUpstream(t)
		var mu sync.Mutex
		var assistantTranscripts []string

		session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
			AssistantTranscript: func(text string) {
				mu.Lock()
				assistantTranscripts = append(assistantTranscripts, text)
				mu.Unlock()
			},
		}, nil)

		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_same_1"})
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)

		// 相同 ItemID 在 #1 created 前重复到达 -> 幂等忽略。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_same_1"})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_same_1"}})
		waitOmniActiveResponse(t, session, "resp_same_1")
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
			Type:       omni.EventResponseTextDelta,
			ResponseID: "resp_same_1",
			ItemID:     "item_same_1",
			Delta:      "单次回复不重复。",
		})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_same_1", Status: "completed"},
		})

		waitAssistantTranscripts(t, &mu, &assistantTranscripts, "单次回复不重复。")
		waitOmniState(t, session, OmniStateReady)
		assertNoRealtimeEvent(t, upstream.events, 120*time.Millisecond)
	})
}

// c) response #1 已 active（空白回复 / 空 done）期间到达的一次或多次 speech_stopped 不被吞，
// 且相邻多次 speech_stopped 合并为恰好一次 response.create #2，不产生重复回复；
// 同时覆盖空闲时同 ItemID 相邻重复 speech_stopped 也不产生重复 response.create。
func TestOmniSTTSplitSpeechStoppedWhileActiveCoalescesIntoSingleFollowUp(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var mu sync.Mutex
	var assistantTranscripts []string
	turnEndedCh := make(chan TurnEnded, 4)

	session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu.Lock()
			assistantTranscripts = append(assistantTranscripts, text)
			mu.Unlock()
		},
		TurnEnded: func(ended TurnEnded) {
			turnEndedCh <- ended
		},
	}, nil)

	// 1. 触发 response #1 并使其进入 active，仅返回空白文本。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_blank"})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_blank"}})
	waitOmniActiveResponse(t, session, "resp_blank")
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
		Type:       omni.EventResponseTextDelta,
		ResponseID: "resp_blank",
		ItemID:     "item_blank",
		Delta:      "   ",
	})

	// 2. #1 仍 active 期间连续到达 3 次 speech_stopped：不应立即发 create，但必须记住 pending 并合并。
	for i := range 3 {
		writeRealtimeEvent(t, conn, omni.SpeechEvent{
			Type:   omni.EventInputAudioBufferSpeechStopped,
			ItemID: fmt.Sprintf("u_active_burst_%d", i),
		})
	}
	waitOmniCondition(t, "active 期间 speech_stopped 置位 vadResponsePending", func() bool {
		session.mu.RLock()
		defer session.mu.RUnlock()
		return session.vadResponsePending
	})
	assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)

	// 3. #1 完成空回复 -> 必须自动发起恰好一次 response.create #2。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_blank", Status: "completed"},
	})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)

	// 4. #2 正常产出有效回复并完成。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_followup"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
		Type:       omni.EventResponseTextDelta,
		ResponseID: "resp_followup",
		ItemID:     "item_followup",
		Delta:      "合并后的有效回复。",
	})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_followup", Status: "completed"},
	})
	waitAssistantTranscripts(t, &mu, &assistantTranscripts, "合并后的有效回复。")
	waitOmniState(t, session, OmniStateReady)
	assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)

	// 5. 空闲态下同 ItemID 相邻发送两次 speech_stopped -> 只应合并发出一次 response.create，不产生重复回复。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_idle_dup"})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_idle_dup"})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_coalesce_idle"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
		Type:       omni.EventResponseTextDelta,
		ResponseID: "resp_coalesce_idle",
		ItemID:     "item_coalesce_idle",
		Delta:      "单次回复。",
	})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_coalesce_idle", Status: "completed"},
	})
	waitAssistantTranscripts(t, &mu, &assistantTranscripts, "合并后的有效回复。", "单次回复。")
	waitOmniState(t, session, OmniStateReady)
	assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)

	select {
	case ended := <-turnEndedCh:
		t.Fatalf("收到非预期 TurnEnded: %+v", ended)
	default:
	}
}

// d) 单段 STT 正常路径回归：speech_started -> speech_stopped -> 恰好一次 response.create ->
// created/delta/done -> Ready，之后不会额外补 create 或触发 TurnTimeout。
func TestOmniSTTSplitSingleSegmentNormalPathRegression(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var mu sync.Mutex
	var assistantTranscripts []string
	var requestErrors atomic.Int32
	turnEndedCh := make(chan TurnEnded, 4)

	session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu.Lock()
			assistantTranscripts = append(assistantTranscripts, text)
			mu.Unlock()
		},
		RequestError: func(string) {
			requestErrors.Add(1)
		},
		TurnEnded: func(ended TurnEnded) {
			turnEndedCh <- ended
		},
	}, func(config *OmniSessionConfig) {
		config.TurnTimeout = 350 * time.Millisecond
	})

	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	waitOmniState(t, session, OmniStateUserSpeaking)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_single"})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)

	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_single"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
		Type:       omni.EventResponseTextDelta,
		ResponseID: "resp_single",
		ItemID:     "item_single",
		Delta:      "单段正常回复。",
	})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_single", Status: "completed"},
	})

	waitAssistantTranscripts(t, &mu, &assistantTranscripts, "单段正常回复。")
	waitOmniState(t, session, OmniStateReady)

	// 超过 TurnTimeout 后确认没有额外 response.create，也没有超时关闭。
	assertNoRealtimeEvent(t, upstream.events, 420*time.Millisecond)
	if got := requestErrors.Load(); got != 0 {
		t.Fatalf("正常路径不应触发 RequestError, got=%d", got)
	}
	select {
	case ended := <-turnEndedCh:
		t.Fatalf("正常路径不应触发 TurnEnded: %+v", ended)
	default:
	}
	if state := session.State(); state != OmniStateReady {
		t.Fatalf("最终状态 = %s, want %s", state, OmniStateReady)
	}
}

// 打断后迟到的 response.created 必须取消。
func TestOmniSTTSplitInterruptClearsPendingAndLateCreatedCancelsZombie(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	turnEndedCh := make(chan TurnEnded, 4)

	session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
		TurnEnded: func(ended TurnEnded) {
			turnEndedCh <- ended
		},
	}, func(config *OmniSessionConfig) {
		config.TurnTimeout = 350 * time.Millisecond
	})

	// 1. 激活 resp_1，期间到达 speech_stopped（置位 vadResponsePending），随后服务端主动 Interrupt。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_z1"})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_1"}})
	waitOmniActiveResponse(t, session, "resp_1")

	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_z2"})
	waitOmniCondition(t, "active 期间 speech_stopped 置位 vadResponsePending", func() bool {
		session.mu.RLock()
		defer session.mu.RUnlock()
		return session.vadResponsePending
	})
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	cancelEv := readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	if string(cancelEv["response_id"]) != `"resp_1"` {
		t.Fatalf("cancel response_id = %s, want \"resp_1\"", string(cancelEv["response_id"]))
	}
	waitOmniState(t, session, OmniStateInterrupted)

	// resp_1 的 cancelled done 到达后不应触发自动补发，且保持 Interrupted 语义。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_1", Status: "cancelled"},
	})
	waitOmniCondition(t, "resp_1 标记 completed", func() bool {
		session.mu.RLock()
		defer session.mu.RUnlock()
		_, done := session.completedResponses["resp_1"]
		return done
	})
	assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)
	if state := session.State(); state != OmniStateInterrupted {
		t.Fatalf("显式 Interrupt 后的 cancelled done 不得改写 Interrupted 状态: got=%s", state)
	}

	// 2. 在 !responseInProgress && state==Interrupted 下收到迟到 response.created（无 pending），
	// 应补发 response.cancel 避免上游残留 zombie active response。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_zombie"}})
	cancelZombie := readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	if string(cancelZombie["response_id"]) != `"resp_zombie"` {
		t.Fatalf("zombie cancel response_id = %s, want \"resp_zombie\"", string(cancelZombie["response_id"]))
	}

	// 3. 模拟状态误卡在 Thinking 且无 active/pending/vadPending 时，收到 cancelled response.done 应恢复 Ready 且不超时。
	session.mu.Lock()
	session.state = OmniStateThinking
	session.mu.Unlock()
	session.noteActivity()

	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_zombie", Status: "cancelled"},
	})
	waitOmniState(t, session, OmniStateReady)

	select {
	case ended := <-turnEndedCh:
		t.Fatalf("恢复为 Ready 后不应触发 TurnEnded: %+v", ended)
	case <-time.After(420 * time.Millisecond):
	}
}

// 待发 VAD 意图不能抢占工具续答。
func TestOmniSTTSplitPendingVADDoesNotRaceWithToolContinuation(t *testing.T) {
	t.Run("continue_then_followup_vad", func(t *testing.T) {
		upstream := newFakeRealtimeUpstream(t)
		var mu sync.Mutex
		var assistantTranscripts []string
		turnEndedCh := make(chan TurnEnded, 4)
		toolEntered := make(chan struct{})
		releaseTool := make(chan struct{})
		var releaseToolOnce sync.Once
		unblockTool := func() { releaseToolOnce.Do(func() { close(releaseTool) }) }
		defer unblockTool()

		session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
			AssistantTranscript: func(text string) {
				mu.Lock()
				assistantTranscripts = append(assistantTranscripts, text)
				mu.Unlock()
			},
			TurnEnded: func(ended TurnEnded) {
				turnEndedCh <- ended
			},
		}, func(config *OmniSessionConfig) {
			config.ToolTimeout = 2 * time.Second
			config.ToolExecutor = func(context.Context, string, string) (string, error) {
				close(toolEntered)
				<-releaseTool
				return `{"weather":"sunny"}`, nil
			}
		})

		// 1. 触发带工具调用的回复。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_tool_1"})
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_tool_1"}})
		waitOmniActiveResponse(t, session, "resp_tool_1")

		writeRealtimeEvent(t, conn, omni.FunctionCallArgumentsDoneEvent{
			Type:       omni.EventResponseFunctionCallArgsDone,
			ResponseID: "resp_tool_1",
			CallID:     "call_weather",
			Name:       "get_weather",
			Arguments:  `{"city":"shanghai"}`,
		})
		select {
		case <-toolEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("工具未开始执行")
		}

		// 2. 工具阻塞期间收到新的 speech_stopped 排队，紧接着 resp_tool_1 完成 response.done。
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_after_tool"})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_tool_1", Status: "completed"},
		})
		waitOmniCondition(t, "resp_tool_1 完成且 vadResponsePending 保留", func() bool {
			session.mu.RLock()
			defer session.mu.RUnlock()
			_, done := session.completedResponses["resp_tool_1"]
			return done && session.vadResponsePending && session.toolBridge.HasPending()
		})
		// 工具仍在执行，绝不能提前抢发 VAD response.create。
		assertNoRealtimeEvent(t, upstream.events, 120*time.Millisecond)

		// 3. 释放工具 -> 必须先发出 function_call_output 与工具续答 response.create，不得触发 OnError 关闭会话。
		unblockTool()
		outputEv := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
		var item omni.ConversationItem
		if err := json.Unmarshal(outputEv["item"], &item); err != nil {
			t.Fatal(err)
		}
		if item.Type != "function_call_output" || item.CallID != "call_weather" {
			t.Fatalf("function_call_output = %+v", item)
		}
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)

		// 4. 工具续答完成 -> 随后自动触发排队的 VAD response.create 并正常回复。
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_tool_cont"}})
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
			Type:       omni.EventResponseTextDelta,
			ResponseID: "resp_tool_cont",
			ItemID:     "item_tool_cont",
			Delta:      "今天晴天。",
		})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_tool_cont", Status: "completed"},
		})

		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_vad_after_tool"}})
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
			Type:       omni.EventResponseTextDelta,
			ResponseID: "resp_vad_after_tool",
			ItemID:     "item_vad_after_tool",
			Delta:      "后续语音回复。",
		})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_vad_after_tool", Status: "completed"},
		})

		waitAssistantTranscripts(t, &mu, &assistantTranscripts, "今天晴天。", "后续语音回复。")
		waitOmniState(t, session, OmniStateReady)
		select {
		case ended := <-turnEndedCh:
			t.Fatalf("工具与排队 VAD 协作不应关闭会话: %+v", ended)
		default:
		}
		assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)
	})

	t.Run("suppress_continue_triggers_queued_vad_via_on_drained", func(t *testing.T) {
		upstream := newFakeRealtimeUpstream(t)
		var mu sync.Mutex
		var assistantTranscripts []string
		turnEndedCh := make(chan TurnEnded, 4)
		toolEntered := make(chan struct{})
		releaseTool := make(chan struct{})
		var releaseToolOnce sync.Once
		unblockTool := func() { releaseToolOnce.Do(func() { close(releaseTool) }) }
		defer unblockTool()

		session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
			AssistantTranscript: func(text string) {
				mu.Lock()
				assistantTranscripts = append(assistantTranscripts, text)
				mu.Unlock()
			},
			TurnEnded: func(ended TurnEnded) {
				turnEndedCh <- ended
			},
		}, func(config *OmniSessionConfig) {
			config.ToolTimeout = 2 * time.Second
			config.ToolExecutor = func(context.Context, string, string) (string, error) {
				close(toolEntered)
				<-releaseTool
				return "", &omni.ToolSuppressContinueError{Output: "已切歌"}
			}
		})

		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_sup_1"})
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_sup_1"}})
		waitOmniActiveResponse(t, session, "resp_sup_1")

		writeRealtimeEvent(t, conn, omni.FunctionCallArgumentsDoneEvent{
			Type:       omni.EventResponseFunctionCallArgsDone,
			ResponseID: "resp_sup_1",
			CallID:     "call_music",
			Name:       "next_track",
			Arguments:  `{}`,
		})
		select {
		case <-toolEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("suppress 工具未开始执行")
		}

		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_sup_followup"})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_sup_1", Status: "completed"},
		})
		waitOmniCondition(t, "resp_sup_1 完成且等待工具收尾", func() bool {
			session.mu.RLock()
			defer session.mu.RUnlock()
			_, done := session.completedResponses["resp_sup_1"]
			return done && session.vadResponsePending && session.toolBridge.HasPending()
		})
		assertNoRealtimeEvent(t, upstream.events, 120*time.Millisecond)

		// 释放 suppressContinue 工具 -> 回传 output 后不走工具续答，由 OnDrained 触发排队的 VAD response.create。
		unblockTool()
		readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)

		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_after_sup"}})
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
			Type:       omni.EventResponseTextDelta,
			ResponseID: "resp_after_sup",
			ItemID:     "item_after_sup",
			Delta:      "静默工具后排队回复。",
		})
		writeRealtimeEvent(t, conn, omni.ResponseEvent{
			Type:     omni.EventResponseDone,
			Response: omni.Response{ID: "resp_after_sup", Status: "completed"},
		})

		waitAssistantTranscripts(t, &mu, &assistantTranscripts, "静默工具后排队回复。")
		waitOmniState(t, session, OmniStateReady)
		select {
		case ended := <-turnEndedCh:
			t.Fatalf("suppressContinue + 排队 VAD 不应关闭会话: %+v", ended)
		default:
		}
		assertNoRealtimeEvent(t, upstream.events, 100*time.Millisecond)
	})
}

// 已按 event_id 处理的错误重放不得撤销下一轮。
func TestOmniSTTSplitFastRejectEventIDAndReplay(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	var errorsSeen atomic.Int32
	s, conn := startFakeOmniVADSession(t, up, OmniCallbacks{RequestError: func(string) { errorsSeen.Add(1) }}, nil)
	for i := range 8 {
		id := fmt.Sprintf("fast-%d", i)
		writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: id})
		first := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
		conflict := omni.ErrorEvent{Type: omni.EventError, EventID: "srv-" + id, Error: omni.ErrorDetail{Type: "invalid_request_error", Message: "当前已有正在生成的回复"}}
		writeRealtimeEvent(t, conn, conflict)
		second := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
		writeRealtimeEvent(t, conn, conflict)
		writeRealtimeEvent(t, conn, conflict)
		writeRealtimeEvent(t, conn, omni.ErrorEvent{Type: omni.EventError, Error: omni.ErrorDetail{Type: "invalid_request_error", EventID: second, Code: "conversation_already_has_active_response", Message: "Wait until completed or cancelled"}})
		third := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
		if first == second || first == third || second == third {
			t.Fatal("重试复用发送 ID")
		}
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: id}})
		waitOmniActiveResponse(t, s, id)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: id, Status: "completed"}})
		waitOmniState(t, s, OmniStateReady)
	}
	if errorsSeen.Load() != 0 {
		t.Fatalf("重复投递消耗重试预算或触发错误: %d", errorsSeen.Load())
	}
}

func TestOmniSTTSplitRejectOwnershipAndACKs(t *testing.T) {
	t.Run("bounded_server_error_ids", func(t *testing.T) {
		s := &OmniSession{state: OmniStateReady, pendingUpdates: maxRecentOmniIDs + 3}
		reject := func(id string) {
			s.handleDrainEvent(&omni.ErrorEvent{Type: omni.EventError, EventID: id, Error: omni.ErrorDetail{
				Type: "invalid_request_error", Param: "session.tools",
			}})
		}
		for n := range maxRecentOmniIDs {
			reject(fmt.Sprint(n))
		}
		reject("")
		reject("0")
		if s.pendingUpdates != 2 {
			t.Fatal("空 ID 不应进入缓存并挤出最旧非空 ID")
		}
		reject("new")
		reject("0")
		if s.pendingUpdates != 0 {
			t.Fatal("缓存未按 FIFO 淘汰旧 ID")
		}
	})
	for _, drain := range []bool{false, true} {
		t.Run(fmt.Sprintf("drain=%t", drain), func(t *testing.T) {
			lc := &omniResponseLifecycle{eventID: "pending", source: omniResponseSourceVAD}
			s := &OmniSession{state: OmniStateThinking, responseInProgress: true, pendingResponses: []*omniResponseLifecycle{lc}}
			handle := s.handleEvent
			if drain {
				s.startDrain()
				handle = s.handleDrainEvent
			}
			reject := func(detail omni.ErrorDetail, updates, commits int) {
				t.Helper()
				detail.Type = "invalid_request_error"
				handle(&omni.ErrorEvent{Type: omni.EventError, Error: detail})
				if len(s.pendingResponses) != 1 || s.pendingResponses[0] != lc || !s.responseInProgress ||
					s.vadRateProbe != nil || s.pendingUpdates != updates || s.pendingCommits != commits {
					t.Fatalf("错误 %+v 误清 pending 或消费 ACK: pending=%d update=%d commit=%d", detail, len(s.pendingResponses), s.pendingUpdates, s.pendingCommits)
				}
			}
			for _, detail := range []omni.ErrorDetail{
				{Message: "No active response found"}, {Message: "Conversation already has an item with this ID"},
				{Code: "response_cancel_not_active"}, {Message: "invalid session.tools"},
				{Param: "response.cancel"}, {Param: "input_audio_buffer.append"}, {Param: "session.tools"},
				{Param: "response.cancel", Code: "conversation_already_has_active_response"},
				{Param: "input_audio_buffer.append", Code: "rate_limit_exceeded"},
				{EventID: "unrelated", Message: "Too many requests"},
			} {
				reject(detail, 0, 0)
			}
			s.pendingUpdates, s.pendingCommits = 1, 1
			reject(omni.ErrorDetail{Code: "response_cancel_not_active"}, 1, 1)
			reject(omni.ErrorDetail{Param: "input_audio_buffer.append"}, 1, 1)
			reject(omni.ErrorDetail{}, 1, 1)
			reject(omni.ErrorDetail{Param: "session.tools"}, 0, 1)
			reject(omni.ErrorDetail{}, 0, 1)
			reject(omni.ErrorDetail{Code: "invalid_commit"}, 0, 0)
			conflict := &omni.ErrorEvent{Type: omni.EventError, EventID: "server-1", Error: omni.ErrorDetail{Type: "invalid_request_error", Code: "conversation_already_has_active_response", Message: "Wait until the response is completed or cancelled"}}
			handle(conflict)
			if len(s.pendingResponses) != 0 || s.responseInProgress {
				t.Fatal("肯定式冲突未清理")
			}
			s.pendingResponses = []*omniResponseLifecycle{lc}
			handle(conflict)
			if len(s.pendingResponses) != 1 {
				t.Fatal("重复错误误清后续 pending")
			}
		})
	}
}
