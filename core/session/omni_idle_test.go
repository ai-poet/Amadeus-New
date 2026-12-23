package session

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniIdleErrorEvent(t *testing.T) {
	recording := newOmniRecording()
	session, conn := startFakeOmniSession(t, newFakeRealtimeUpstream(t), recording.callbacks())
	writeRealtimeEvent(t, conn, omni.ErrorEvent{Type: omni.EventError, Error: omni.ErrorDetail{
		Type: "server_error", Message: "NO USER INPUT received",
	}})
	assertOmniIdleEnd(t, session, recording.endedCh, TurnEndedUpstreamIdle, time.Second)
}

func assertOmniIdleEnd(t *testing.T, session *OmniSession, ended <-chan TurnEnded, want TurnEndReason, timeout time.Duration) {
	t.Helper()
	select {
	case event := <-ended:
		if event.Reason != want || (event.Err != nil) != (want == TurnEndedUpstreamIdle) || session.State() != OmniStateClosed {
			t.Fatalf("期望 %s，收到 %+v，状态 %s", want, event, session.State())
		}
	case <-time.After(timeout):
		t.Fatalf("等待 %s 超时，状态 %s", want, session.State())
	}
}

func assertNoOmniEnd(t *testing.T, ended <-chan TurnEnded, duration time.Duration) {
	t.Helper()
	select {
	case event := <-ended:
		t.Fatalf("收到意外的 TurnEnded: %+v", event)
	case <-time.After(duration):
	}
}

func TestOmniIdleCloseFiresOnce(t *testing.T) {
	recording := newOmniRecording()
	session, _ := startFakeOmniSessionWithConfig(t, newFakeRealtimeUpstream(t), recording.callbacks(), func(cfg *OmniSessionConfig) {
		cfg.IdleClose = time.Second
	})
	assertNoOmniEnd(t, recording.endedCh, 750*time.Millisecond)
	assertOmniIdleEnd(t, session, recording.endedCh, TurnEndedIdleClosed, 1750*time.Millisecond)
	assertNoOmniEnd(t, recording.endedCh, 500*time.Millisecond)
}

func TestOmniIdleTimerResetsOnInput(t *testing.T) {
	recording := newOmniRecording()
	session, _ := startFakeOmniSessionWithConfig(t, newFakeRealtimeUpstream(t), recording.callbacks(), func(cfg *OmniSessionConfig) {
		cfg.IdleClose = time.Second
		cfg.InputFormat = AudioFormat{Format: "pcm", SampleRate: 16000, Channels: 1}
	})
	for range 3 {
		assertNoOmniEnd(t, recording.endedCh, 400*time.Millisecond)
		if err := session.AppendAudio([]byte{0, 0}); err != nil {
			t.Fatal(err)
		}
	}
	assertNoOmniEnd(t, recording.endedCh, 800*time.Millisecond)
	assertOmniIdleEnd(t, session, recording.endedCh, TurnEndedIdleClosed, 800*time.Millisecond)
	assertNoOmniEnd(t, recording.endedCh, 100*time.Millisecond)
}

func TestOmniIdleCloseDisabled(t *testing.T) {
	recording := newOmniRecording()
	session, _ := startFakeOmniSessionWithConfig(t, newFakeRealtimeUpstream(t), recording.callbacks(), func(cfg *OmniSessionConfig) {
		cfg.IdleClose = 0
	})
	assertNoOmniEnd(t, recording.endedCh, 1500*time.Millisecond)
	if session.State() != OmniStateReady {
		t.Fatalf("禁用后状态 = %s", session.State())
	}
}

func TestOmniIdleCloseWaitsForPlayback(t *testing.T) {
	var pending atomic.Bool
	recording := newOmniRecording()
	callbacks := recording.callbacks()
	callbacks.PlaybackPending = pending.Load
	session, conn := startFakeOmniSessionWithConfig(t, newFakeRealtimeUpstream(t), callbacks, func(cfg *OmniSessionConfig) {
		cfg.IdleClose = 400 * time.Millisecond
	})
	if err := session.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "你好"}}); err != nil {
		t.Fatal(err)
	}
	response := omni.Response{ID: "busy"}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: response})
	assertNoOmniEnd(t, recording.endedCh, 600*time.Millisecond)
	pending.Store(true)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: response})
	waitOmniState(t, session, OmniStateReady)
	assertNoOmniEnd(t, recording.endedCh, 300*time.Millisecond)
	pending.Store(false)
	assertOmniIdleEnd(t, session, recording.endedCh, TurnEndedIdleClosed, 350*time.Millisecond)
}

func TestOmniUpstreamIdleCloseIsQuiet(t *testing.T) {
	closeIdle := func(t *testing.T, conn *websocket.Conn) {
		t.Helper()
		msg := websocket.FormatCloseMessage(1007, "Your session was closed because no user input was received for 300 seconds.")
		if err := conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("turn", func(t *testing.T) {
		recording := newOmniRecording()
		session, conn := startFakeOmniSession(t, newFakeRealtimeUpstream(t), recording.callbacks())
		closeIdle(t, conn)
		assertOmniIdleEnd(t, session, recording.endedCh, TurnEndedUpstreamIdle, time.Second)
	})
}
