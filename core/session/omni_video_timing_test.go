package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func startOmniVideoSession(t *testing.T) (*ChatSession, *fakeRealtimeUpstream, *websocket.Conn) {
	t.Helper()
	session, up, conn, _ := startLocalTestSession(t, nil, Options{NativeAudio: true})
	return session, up, conn
}

func drainRealtimeEvents(events <-chan map[string]json.RawMessage) []map[string]json.RawMessage {
	var drained []map[string]json.RawMessage
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return drained
			}
			drained = append(drained, event)
		case <-timer.C:
			return drained
		}
	}
}

func appendVideoTestAudio(t *testing.T, session *ChatSession, up *fakeRealtimeUpstream) {
	t.Helper()
	if err := session.omniSession.AppendAudio(make([]byte, 1920)); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferAppend)
}

func cacheVideoTestFrame(t *testing.T, session *ChatSession, id byte) string {
	t.Helper()
	frame := base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xe0, 0, 0x10, 'J', 'F', 'I', 'F', id})
	session.cacheVideoFrame(frame)
	return frame
}

func expectOmniVideoFrame(t *testing.T, up *fakeRealtimeUpstream, want string) {
	t.Helper()
	event := readRealtimeEvent(t, up.events, omni.EventInputImageBufferAppend)
	var got string
	if err := json.Unmarshal(event["image"], &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("上游收到图像 %q，期望 %q", got, want)
	}
}

func expectCachedVideoFrame(t *testing.T, session *ChatSession, want string) {
	t.Helper()
	session.videoFrameMu.RLock()
	defer session.videoFrameMu.RUnlock()
	if frames := session.videoFrameBuffer; len(frames) != 1 || frames[0].Image != want {
		t.Fatalf("缓存帧为 %v，期望只保留 %q", frames, want)
	}
}

func TestOmniVideoFrameSentBeforeSpeechStopped(t *testing.T) {
	session, up, conn := startOmniVideoSession(t)
	appendVideoTestAudio(t, session, up)
	frame := cacheVideoTestFrame(t, session, 1)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame)

	// 最后一包音频之后才到达的帧不能在 speech_stopped 触发的回复中补发。
	late := cacheVideoTestFrame(t, session, 2)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("response.create 后收到额外事件 %v", extra)
	}
	expectCachedVideoFrame(t, session, late)
}

func stopManualVideoTurn(t *testing.T, session *ChatSession, up *fakeRealtimeUpstream) {
	t.Helper()
	if err := session.omniSession.startInput("manual"); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	appendVideoTestAudio(t, session, up)
	frame := cacheVideoTestFrame(t, session, 1)
	if err := session.omniSession.stopInput(); err != nil {
		t.Fatal(err)
	}
	expectOmniVideoFrame(t, up, frame)
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferCommit)
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
}

func TestOmniVideoFrameSentBeforeCommitInManualMode(t *testing.T) {
	session, up, _ := startOmniVideoSession(t)
	stopManualVideoTurn(t, session, up)
}

func TestOmniVideoFrameAfterStopNotSentInSameTurn(t *testing.T) {
	session, up, _ := startOmniVideoSession(t)
	stopManualVideoTurn(t, session, up)
	late := cacheVideoTestFrame(t, session, 2)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("stop 后收到额外事件 %v", extra)
	}
	expectCachedVideoFrame(t, session, late)
}

func TestOmniVideoFrameNotDuplicatedWithinTurn(t *testing.T) {
	session, up, _ := startOmniVideoSession(t)
	frame := cacheVideoTestFrame(t, session, 1)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, frame)
	appendVideoTestAudio(t, session, up)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("第二包音频后收到额外事件 %v", extra)
	}
}

func TestOmniTextOnlyTurnStillInjectsVideoFrames(t *testing.T) {
	session, up, _ := startOmniVideoSession(t)
	frame := cacheVideoTestFrame(t, session, 1)
	if err := session.omniSession.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	expectOmniVideoFrame(t, up, frame)
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
}

func TestOmniVideoControlAndSpeechStoppedPauseSilenceFlush(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, conn := startOmniVideoSession(t)

	// 1. server_vad 静默态下收到 video_control start：先缓存在本地，不把前置首帧提前塞进上游。
	session.HandleVideoControl("start")
	cacheVideoTestFrame(t, session, 1) // 旧前置帧
	appendVideoTestAudio(t, session, up)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("speech_started 前不应提前注入视频帧，收到 %v", extra)
	}
	rear := cacheVideoTestFrame(t, session, 2) // 切后置后的新帧

	// 2. 用户开口 speech_started -> 只注入最新 1 帧 rear，丢弃旧前置帧。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	waitOmniState(t, session.omniSession, OmniStateUserSpeaking)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, rear)

	// 3. speech_stopped -> 携带视频通话防复读/禁拍照指令的 response.create，并暂停静默期灌帧。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "item_v1"})
	createEv := readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	var respReq omni.ResponseRequest
	if err := json.Unmarshal(createEv["response"], &respReq); err != nil {
		t.Fatalf("解析 response.create.response 失败: %v", err)
	}
	if !strings.Contains(respReq.Instructions, videoCallLiveTurnInstructions) {
		t.Fatalf("视频通话语音轮缺少防复读/实时画面指令: got=%q", respReq.Instructions)
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_v1"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_v1", Status: "completed"}})
	waitOmniState(t, session.omniSession, OmniStateReady)

	// 4. speech_stopped 之后的静默期到来的帧不得提前塞进上游；若期间收到 video_control stop 更不会跨 stop 泄漏。
	silenceFrame := cacheVideoTestFrame(t, session, 3)
	appendVideoTestAudio(t, session, up)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("speech_stopped 后的静默期不应提前注入视频帧，收到 %v", extra)
	}
	expectCachedVideoFrame(t, session, silenceFrame)

	session.HandleVideoControl("stop")
	session.videoFrameMu.RLock()
	left := len(session.videoFrameBuffer)
	session.videoFrameMu.RUnlock()
	if left != 0 {
		t.Fatalf("video_control stop 应清空缓存，实际剩余 %d", left)
	}
}

func TestOmniSpeechStartedCancelsPendingToolAfterResponseDone(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	toolEntered := make(chan struct{})
	toolCancelled := make(chan struct{})
	var requestErrCount atomic.Int32

	session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
		RequestError: func(string) {
			requestErrCount.Add(1)
		},
	}, func(config *OmniSessionConfig) {
		config.ToolTimeout = 5 * time.Second
		config.ToolExecutor = func(ctx context.Context, _, _ string) (string, error) {
			close(toolEntered)
			<-ctx.Done()
			close(toolCancelled)
			return "", ctx.Err()
		}
	})

	// 1. 第一轮触发耗时工具并收到 response.done，进入「response 已完成但工具仍在途」窗口。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_cam_1"})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_cam_1"}})
	waitOmniActiveResponse(t, session, "resp_cam_1")
	writeRealtimeEvent(t, conn, omni.FunctionCallArgumentsDoneEvent{
		Type:       omni.EventResponseFunctionCallArgsDone,
		ResponseID: "resp_cam_1",
		CallID:     "call_cam_timeout",
		Name:       "self_camera_take_photo",
		Arguments:  `{"question":"这是谁"}`,
	})
	select {
	case <-toolEntered:
	case <-time.After(time.Second):
		t.Fatal("工具未进入执行")
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{
		Type:     omni.EventResponseDone,
		Response: omni.Response{ID: "resp_cam_1", Status: "completed"},
	})
	waitOmniState(t, session, OmniStateReady)
	if !session.toolBridge.HasPending() {
		t.Fatal("response.done 后阻塞工具应仍处于 pending")
	}

	// 2. 用户重新开口 speech_started -> 立即取消旧工具，不得继续发送已失效的 function_call_output。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "u_cam_2"})
	select {
	case <-toolCancelled:
	case <-time.After(time.Second):
		t.Fatal("speech_started 未取消已 response.done 后的挂起工具")
	}
	if session.toolBridge.HasPending() {
		t.Fatal("取消后 toolBridge.HasPending 应为 false")
	}

	// 3. 用户说完 speech_stopped -> 立即发出新一轮 response.create，无多余 function_call_output 与报错。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_cam_2"})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	if extra := drainRealtimeEvents(upstream.events); len(extra) != 0 {
		t.Fatalf("不应再回传旧工具输出或多余请求，收到 %v", extra)
	}
	if got := requestErrCount.Load(); got != 0 {
		t.Fatalf("不应触发 RequestError，实际 %d 次", got)
	}
}

func TestOmniRejectedFunctionCallOutputRecoversQueuedVADWithoutErrorSpam(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	toolEntered := make(chan struct{})
	releaseTool := make(chan struct{})
	var requestErrCount atomic.Int32

	session, conn := startFakeOmniVADSession(t, upstream, OmniCallbacks{
		RequestError: func(string) {
			requestErrCount.Add(1)
		},
	}, func(config *OmniSessionConfig) {
		config.ToolTimeout = 2 * time.Second
		config.ToolExecutor = func(context.Context, string, string) (string, error) {
			close(toolEntered)
			<-releaseTool
			return `{"error":"timeout"}`, nil
		}
	})

	// 触发工具并完成 response.done，同时有一条排队的 speech_stopped（模拟竞态：未经过 speech_started 取消）。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_r1"})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_r1"}})
	waitOmniActiveResponse(t, session, "resp_r1")
	writeRealtimeEvent(t, conn, omni.FunctionCallArgumentsDoneEvent{
		Type:       omni.EventResponseFunctionCallArgsDone,
		ResponseID: "resp_r1",
		CallID:     "call_stale_1",
		Name:       "self_camera_take_photo",
		Arguments:  `{}`,
	})
	<-toolEntered
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: "u_r2"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_r1", Status: "completed"}})

	// 放行工具：发出 function_call_output 与工具续答 response.create。
	close(releaseTool)
	readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	contEv := readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	var contEventID string
	if err := json.Unmarshal(contEv["event_id"], &contEventID); err != nil {
		t.Fatal(err)
	}

	// 上游先拒 Unknown function call id，再拒 Cannot create response after rejected function_call_output。
	writeRealtimeEvent(t, conn, omni.ErrorEvent{
		EventID: "err_unknown_call",
		Type:    omni.EventError,
		Error: omni.ErrorDetail{
			Type:    "invalid_request_error",
			Message: "Unknown function call id: call_stale_1",
		},
	})
	writeRealtimeEvent(t, conn, omni.ErrorEvent{
		EventID: "err_after_rejected_output",
		Type:    omni.EventError,
		Error: omni.ErrorDetail{
			Type:    "invalid_request_error",
			EventID: contEventID,
			Message: "Cannot create response after rejected function_call_output; submit valid input or retry for the current input",
		},
	})

	// 被拒续答清理后必须自动补发排队的 VAD response.create，且不因被拒工具续答误报 RequestError。
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	if got := requestErrCount.Load(); got != 0 {
		t.Fatalf("已有排队 VAD 接管恢复时不应误报 RequestError，实际 %d 次", got)
	}
}
