package session

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniVideoFramePerTurnCap(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, _ := startOmniVideoSession(t)
	for id := byte(1); id <= 4; id++ {
		frame := cacheVideoTestFrame(t, session, id)
		appendVideoTestAudio(t, session, up)
		if id <= 2 {
			expectOmniVideoFrame(t, up, frame)
		}
	}
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("达到每轮 2 帧上限后收到 %d 条额外事件", len(extra))
	}
	session.videoFrameMu.RLock()
	defer session.videoFrameMu.RUnlock()
	if got := len(session.videoFrameBuffer); got != 2 {
		t.Fatalf("达到上限后应保留后两帧，实际缓存 %d 帧", got)
	}
}

func TestOmniVideoMinFrameInterval(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 300 * time.Millisecond
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, _ := startOmniVideoSession(t)
	first := cacheVideoTestFrame(t, session, 1)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, first)

	second := cacheVideoTestFrame(t, session, 2)
	appendVideoTestAudio(t, session, up)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("未到最小间隔时收到 %d 条额外事件", len(extra))
	}
	expectCachedVideoFrame(t, session, second)

	time.Sleep(350 * time.Millisecond)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, second)
}

func TestOmniVideoOversizeFrameSkipped(t *testing.T) {
	session, up, _ := startOmniVideoSession(t)
	raw := make([]byte, omniVideoMaxFrameBytes+1024)
	copy(raw, []byte{0xff, 0xd8, 0xff, 0xe0})
	session.cacheVideoFrame(base64.StdEncoding.EncodeToString(raw))
	appendVideoTestAudio(t, session, up)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("跳过超大帧后收到 %d 条额外事件", len(extra))
	}
	session.videoFrameMu.RLock()
	defer session.videoFrameMu.RUnlock()
	if got := len(session.videoFrameBuffer); got != 0 {
		t.Fatalf("超大帧应被消费，实际缓存 %d 帧", got)
	}
}

func TestOmniVideoKeepsNewestWithinRemainingCap(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 0
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, _ := startOmniVideoSession(t)
	session.cacheVideoFrame("invalid!")
	first := cacheVideoTestFrame(t, session, 1)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, first)

	cacheVideoTestFrame(t, session, 2)
	newest := cacheVideoTestFrame(t, session, 3)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, newest)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("只剩一个名额时收到 %d 条额外事件", len(extra))
	}
}

func TestOmniVideoFlushGuards(t *testing.T) {
	session, _, _ := startOmniVideoSession(t)
	session.omniSession.mu.RLock()
	client := session.omniSession.client
	session.omniSession.mu.RUnlock()

	cfg := OmniSessionConfig{TakeVideoFrames: func() []VideoFrame {
		t.Fatal("无法发送时不应取走缓存帧")
		return nil
	}}
	for name, s := range map[string]*OmniSession{
		"nil_client": {state: OmniStateReady, config: cfg},
		"closing":    {state: OmniStateClosing, client: client, config: cfg},
		"closed":     {state: OmniStateClosed, client: client, config: cfg},
		"nil_take":   {state: OmniStateReady, client: client},
	} {
		s.decodeMu.Lock()
		sent := s.flushTurnVideoFrames("audio_append")
		s.decodeMu.Unlock()
		if sent != 0 {
			t.Errorf("%s 意外发送 %d 帧", name, sent)
		}
	}
}

func TestOmniVideoFlushSendsOnlyNewestSingleFramePerInterval(t *testing.T) {
	previous := omniVideoMinFrameInterval
	omniVideoMinFrameInterval = 50 * time.Millisecond
	defer func() { omniVideoMinFrameInterval = previous }()

	session, up, _ := startOmniVideoSession(t)
	// 缓冲里同时有旧前置帧和最新后置帧：首包音频只能发最新帧，丢弃旧帧，并保留第 2 帧名额给说话期新帧。
	cacheVideoTestFrame(t, session, 1)
	freshRear := cacheVideoTestFrame(t, session, 2)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, freshRear)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("同一次 flush 不应连续突发多帧，额外收到 %d 条事件", len(extra))
	}

	// 超过最小间隔后，说话期间新到达的帧应占用第 2 帧名额正常发出。
	time.Sleep(60 * time.Millisecond)
	speakingFresh := cacheVideoTestFrame(t, session, 3)
	appendVideoTestAudio(t, session, up)
	expectOmniVideoFrame(t, up, speakingFresh)
	if extra := drainRealtimeEvents(up.events); len(extra) != 0 {
		t.Fatalf("发出第 2 帧后不应有额外事件，收到 %d 条", len(extra))
	}
}

func TestOmniVideoTextTurnCommitsOnlyNewestCachedFrame(t *testing.T) {
	session, up, conn := startOmniVideoSession(t)
	cacheVideoTestFrame(t, session, 1)
	newest := cacheVideoTestFrame(t, session, 2)

	done := make(chan error, 1)
	go func() {
		done <- session.omniSession.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "现在看到了什么"}})
	}()

	readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferAppend)
	expectOmniVideoFrame(t, up, newest)
	readRealtimeEvent(t, up.events, omni.EventInputAudioBufferCommit)
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted})
	readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	readRealtimeEvent(t, up.events, omni.EventConversationItemCreate)
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	if err := <-done; err != nil {
		t.Fatalf("CreateUserMessage failed: %v", err)
	}
}
