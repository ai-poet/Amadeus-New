package session

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniVADRejectionClearsAbandonedRetry(t *testing.T) {
	for _, manual := range []bool{false, true} {
		s := &OmniSession{
			state: OmniStateThinking, manualInput: manual, responseInProgress: true,
			vadIntentSeq: 1, vadRetryIntentSeq: 1, vadRetryCount: maxVADRejectRetries,
			vadRetryLifecycle: &omniResponseLifecycle{vadIntentSeq: 1},
			pendingResponses: []*omniResponseLifecycle{
				{source: omniResponseSourceVAD, eventID: "create", vadIntentSeq: 1},
			},
		}
		s.config.Session.TurnDetection = qwenTurnDetectionForConfig(nil)
		got := s.rejectPendingRequest(omni.ErrorDetail{EventID: "create"}, "", false, rejectConflict)
		if got != omniRejectUnrecoverable || s.state != OmniStateReady || s.explicitResponseBlockedLocked() {
			t.Fatalf("manual=%t: rejection=%v state=%v retry=%v", manual, got, s.state, s.vadRetryLifecycle)
		}
	}
}

func TestOmniExplicitCreateAckTimeoutRetriesOnceThenRecovers(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	var replies, texts, usages atomic.Int32
	s, conn := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{
		TurnEnded:    func(e TurnEnded) { t.Errorf("意外结束: %+v", e) },
		RequestError: func(code string) { t.Errorf("意外 RequestError: %s", code) },
		Text: func(delta string) {
			if delta != "恢复回复。" {
				t.Errorf("意外文本: %q", delta)
			}
			texts.Add(1)
		},
		Usage: func(u omni.Usage) {
			if u.TotalTokens != 18 {
				t.Errorf("意外 usage: %+v", u)
			}
			usages.Add(1)
		},
		ResponseDone: func(id string) {
			if id != "resp_2" {
				t.Errorf("意外 ResponseDone id: %s", id)
			}
			replies.Add(1)
		},
	}, func(c *OmniSessionConfig) {
		c.TurnTimeout = 300 * time.Millisecond
	})

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "hi"}})
	}()
	readRealtimeEvent(t, up.events, omni.EventConversationItemCreate)
	firstID := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
	if err := <-errCh; err != nil {
		t.Fatalf("CreateUserMessage 失败: %v", err)
	}

	// 首次不回 response.created，等 ACK 超时补发第二次 response.create。
	secondID := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
	if secondID == "" || secondID == firstID {
		t.Fatalf("重试 event_id 异常: first=%q second=%q", firstID, secondID)
	}

	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_2"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "resp_2", ItemID: "resp_2", Delta: "恢复回复。"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type: omni.EventResponseDone,
		Response: omni.Response{
			ID:     "resp_2",
			Status: "completed",
			Usage:  &omni.ResponseUsage{TotalTokens: 18},
		},
	})

	waitOmniCondition(t, "重试回复完成并恢复就绪", func() bool {
		return s.State() == OmniStateReady && replies.Load() == 1
	})
	assertNoRealtimeEvent(t, up.events, 210*time.Millisecond)
	if s.State() != OmniStateReady {
		t.Fatalf("恢复后状态=%s，期望 %s", s.State(), OmniStateReady)
	}
	_ = s.Close()

	if texts.Load() != 1 || usages.Load() != 1 {
		t.Fatalf("计数异常: texts=%d usages=%d",
			texts.Load(), usages.Load())
	}
}

func TestOmniExplicitCreateAckTimeoutTwiceEndsSession(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	endedCh := make(chan TurnEnded, 2)
	s, _ := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{
		TurnEnded:    func(e TurnEnded) { endedCh <- e },
		RequestError: func(code string) { t.Errorf("二次超时应走 TurnEnded 而非 RequestError: %s", code) },
	}, func(c *OmniSessionConfig) {
		c.TurnTimeout = 300 * time.Millisecond
	})

	if err := s.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "hi"}}); err != nil {
		t.Fatalf("CreateUserMessage 失败: %v", err)
	}
	readRealtimeEvent(t, up.events, omni.EventConversationItemCreate)
	firstID := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
	secondID := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
	if secondID == "" || secondID == firstID {
		t.Fatalf("重试 event_id 异常: first=%q second=%q", firstID, secondID)
	}

	select {
	case ended := <-endedCh:
		if ended.Reason != TurnEndedUpstreamTimeout || !errors.Is(ended.Err, context.DeadlineExceeded) {
			t.Fatalf("TurnEnded 异常: %+v", ended)
		}
	case <-time.After(time.Second):
		t.Fatalf("等待二次 ACK 超时结束会话超时，状态=%s", s.State())
	}
	assertNoRealtimeEvent(t, up.events, 210*time.Millisecond)
	if s.State() != OmniStateClosed {
		t.Fatalf("期望状态 closed，得到 %s", s.State())
	}
}

func TestOmniExplicitCreateAckTimeoutLateCreatedIsIgnored(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	var replies, texts, histories, usages atomic.Int32
	s, conn := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{
		TurnEnded:    func(e TurnEnded) { t.Errorf("意外结束: %+v", e) },
		RequestError: func(code string) { t.Errorf("意外 RequestError: %s", code) },
		Text: func(delta string) {
			if delta != "新轮回复。" {
				t.Errorf("不应输出旧回复内容: %q", delta)
			}
			texts.Add(1)
		},
		AssistantTranscript: func(text string) {
			if text != "新轮回复。" {
				t.Errorf("历史记录错绑: %q", text)
			}
			histories.Add(1)
		},
		Usage: func(u omni.Usage) {
			if u.TotalTokens != 12 {
				t.Errorf("usage 错绑: %+v", u)
			}
			usages.Add(1)
		},
		ResponseDone: func(id string) {
			if id != "resp_new" {
				t.Errorf("ResponseDone 错绑: %s", id)
			}
			replies.Add(1)
		},
	}, func(c *OmniSessionConfig) {
		c.TurnTimeout = 400 * time.Millisecond
	})

	if err := s.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "hi"}}); err != nil {
		t.Fatalf("CreateUserMessage 失败: %v", err)
	}
	readRealtimeEvent(t, up.events, omni.EventConversationItemCreate)
	firstID := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
	secondID := readRealtimeEventID(t, readRealtimeEvent(t, up.events, omni.EventResponseCreate))
	if secondID == "" || secondID == firstID {
		t.Fatalf("重试 event_id 异常: first=%q second=%q", firstID, secondID)
	}

	// 重试发出后，先到迟到的旧 created，再到新轮 created。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_old"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_new"}})

	cancelEv := readRealtimeEvent(t, up.events, omni.EventResponseCancel)
	if string(cancelEv["response_id"]) != `"resp_old"` {
		t.Fatalf("期望取消 resp_old，得到 %s", cancelEv["response_id"])
	}

	// 旧回复的迟到输出和 done 必须被忽略，不能污染新轮。
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "resp_old", ItemID: "resp_old", Delta: "旧轮垃圾。"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_old", Status: "cancelled", Usage: &omni.ResponseUsage{TotalTokens: 99}},
	})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "resp_new", ItemID: "resp_new", Delta: "新轮回复。"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_new", Status: "completed", Usage: &omni.ResponseUsage{TotalTokens: 12}},
	})

	waitOmniCondition(t, "新轮回复完成并恢复就绪", func() bool {
		return s.State() == OmniStateReady && replies.Load() == 1
	})
	assertNoRealtimeEvent(t, up.events, 250*time.Millisecond)
	_ = s.Close()

	if texts.Load() != 1 || histories.Load() != 1 || usages.Load() != 1 {
		t.Fatalf("计数异常: texts=%d histories=%d usages=%d",
			texts.Load(), histories.Load(), usages.Load())
	}
}

func TestOmniExplicitCreateAckTimeoutCancelledNoRetry(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	s, _ := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{
		TurnEnded:    func(e TurnEnded) { t.Errorf("已打断的请求超时不应结束会话: %+v", e) },
		RequestError: func(code string) { t.Errorf("已打断的请求超时不应触发 RequestError: %s", code) },
	}, func(c *OmniSessionConfig) {
		c.TurnTimeout = 300 * time.Millisecond
	})

	if err := s.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "hi"}}); err != nil {
		t.Fatalf("CreateUserMessage 失败: %v", err)
	}
	readRealtimeEvent(t, up.events, omni.EventConversationItemCreate)
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)

	if err := s.Interrupt(); err != nil {
		t.Fatalf("Interrupt 失败: %v", err)
	}
	waitOmniState(t, s, OmniStateInterrupted)

	// ACK 超时到达后不得补发新的 response.create，也不得 endTurn。
	assertNoRealtimeEvent(t, up.events, 260*time.Millisecond)
	waitOmniCondition(t, "已取消 pending 静默清理", func() bool {
		s.mu.RLock()
		pending := len(s.pendingResponses)
		s.mu.RUnlock()
		return pending == 0
	})
	_ = s.Close()
}

func TestOmniExplicitCreateAckTimeoutPreservesSendTypeAndLateError(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	var textOnlyMu sync.Mutex
	var textOnlyChunks []string
	var textOnlyDone bool
	s, conn := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{
		TurnEnded:    func(e TurnEnded) { t.Errorf("意外结束: %+v", e) },
		RequestError: func(code string) { t.Errorf("纯文字轮迟到旧错不应触发 RequestError: %s", code) },
		TextOnly: func(text string, finished bool) error {
			textOnlyMu.Lock()
			if text != "" {
				textOnlyChunks = append(textOnlyChunks, text)
			}
			if finished {
				textOnlyDone = true
			}
			textOnlyMu.Unlock()
			return nil
		},
	}, func(c *OmniSessionConfig) {
		c.TurnTimeout = 300 * time.Millisecond
	})

	if err := s.createUserMessage(withSuppressTTS(context.Background(), true), []omni.ConversationContent{{Type: "input_text", Text: "静音消息"}}); err != nil {
		t.Fatalf("createUserMessage 失败: %v", err)
	}
	readRealtimeEvent(t, up.events, omni.EventConversationItemCreate)
	firstEv := readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	firstID := readRealtimeEventID(t, firstEv)
	secondEv := readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	secondID := readRealtimeEventID(t, secondEv)
	if secondID == "" || secondID == firstID {
		t.Fatalf("重试 event_id 异常: first=%q second=%q", firstID, secondID)
	}
	var respReq omni.ResponseRequest
	if err := json.Unmarshal(secondEv["response"], &respReq); err != nil {
		t.Fatalf("解析重试 response.create 失败: %v", err)
	}
	if len(respReq.Modalities) != 1 || respReq.Modalities[0] != "text" {
		t.Fatalf("重试未保留 suppressTTS 纯文字模态: %+v", respReq)
	}

	// 迟到的旧 event_id 错误应被 expiredCreates 静默吞掉，不影响新轮。
	writeRealtimeEvent(t, conn, omni.ErrorEvent{
		Type:  omni.EventError,
		Error: omni.ErrorDetail{Type: "invalid_request_error", Code: "response_create_rejected", EventID: firstID},
	})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_text"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "resp_text", ItemID: "resp_text", Delta: "静音恢复。"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_text", Status: "completed", Usage: &omni.ResponseUsage{TotalTokens: 7}},
	})

	waitOmniCondition(t, "纯文字重试回复完成", func() bool {
		textOnlyMu.Lock()
		finished := textOnlyDone
		textOnlyMu.Unlock()
		return s.State() == OmniStateReady && finished
	})
	assertNoRealtimeEvent(t, up.events, 210*time.Millisecond)
	_ = s.Close()

	textOnlyMu.Lock()
	gotText := strings.Join(textOnlyChunks, "")
	textOnlyMu.Unlock()
	if gotText != "静音恢复。" {
		t.Fatalf("纯文字重试结果异常: text=%q", gotText)
	}
}

func TestOmniExplicitCreateAckTimeoutSendFailureEndsSession(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	endedCh := make(chan TurnEnded, 2)
	reqErrCh := make(chan string, 2)
	sendFailErr := errors.New("mock write failure")
	s, _ := startFakeOmniSessionWithConfig(t, up, OmniCallbacks{
		TurnEnded:    func(e TurnEnded) { endedCh <- e },
		RequestError: func(code string) { reqErrCh <- code },
	}, func(c *OmniSessionConfig) {
		c.TurnTimeout = 300 * time.Millisecond
	})

	if err := s.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "hi"}}); err != nil {
		t.Fatalf("CreateUserMessage 失败: %v", err)
	}
	readRealtimeEvent(t, up.events, omni.EventConversationItemCreate)
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)

	s.mu.Lock()
	if len(s.pendingResponses) != 1 {
		s.mu.Unlock()
		t.Fatalf("期望 1 条 pending，得到 %d", len(s.pendingResponses))
	}
	s.pendingResponses[0].sendCreate = func(string) error { return sendFailErr }
	s.mu.Unlock()

	select {
	case ended := <-endedCh:
		if ended.Reason != TurnEndedUpstreamTimeout || !errors.Is(ended.Err, sendFailErr) {
			t.Fatalf("TurnEnded 异常: %+v", ended)
		}
	case <-time.After(time.Second):
		t.Fatalf("等待重试写失败结束会话超时，状态=%s", s.State())
	}
	select {
	case code := <-reqErrCh:
		if code != "response_create_ack_timeout" {
			t.Fatalf("RequestError 错误码=%q，期望 response_create_ack_timeout", code)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到 response_create_ack_timeout RequestError")
	}
	assertNoRealtimeEvent(t, up.events, 210*time.Millisecond)
	if s.State() != OmniStateClosed {
		t.Fatalf("状态/计数异常: state=%s", s.State())
	}
}
