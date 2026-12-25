package session

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

// startSlowFakeQwen starts a Qwen-dialect fake upstream whose server reads
// whole frames (so the handshake can finish) but only after gate is closed;
// a large in-flight write then keeps the socket full while the test drives
// concurrent writes.
func startSlowFakeQwen(t *testing.T, gate chan struct{}) (*OmniSession, chan map[string]json.RawMessage, *websocket.Conn) {
	t.Helper()
	connCh := make(chan *websocket.Conn, 1)
	events := make(chan map[string]json.RawMessage, 256)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connCh <- c
		// One read gives the handshake session.update a place to land; after
		// that, no reads happen until the gate opens, so the client's next
		// writes fill the socket buffers and stay in flight.
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
		<-gate
		for {
			_, payload, err := c.ReadMessage()
			if err != nil {
				return
			}
			var ev map[string]json.RawMessage
			if err := json.Unmarshal(payload, &ev); err != nil {
				return
			}
			events <- ev
		}
	}))
	t.Cleanup(func() { srv.Close() })

	cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
	session, err := NewOmniSession(OmniSessionConfig{
		Session: cfg,
		Upstream: omni.ClientConfig{
			URL:     "ws" + strings.TrimPrefix(srv.URL, "http") + "/api-ws/v1/realtime",
			Model:   "qwen3.8-omni-flash-realtime",
			Dialect: omni.DialectQwen,
		},
		TTSMode:          OmniTTSModeAudio,
		HandshakeTimeout: 5 * time.Second,
		TurnTimeout:      5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	started := make(chan error, 1)
	go func() { started <- session.Start(context.Background()) }()
	c := <-connCh
	writeRealtimeEvent(t, c, omni.SessionEvent{Type: omni.EventSessionCreated})
	time.Sleep(50 * time.Millisecond)
	writeRealtimeEvent(t, c, omni.SessionEvent{Type: omni.EventSessionUpdated})
	if err := <-started; err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitOmniState(t, session, OmniStateReady)
	return session, events, c
}

// TestUpdateToolsClearConcurrentWithInterruptNoPanic is the R-B1 regression:
// clearing tools while an Interrupt (response.cancel write) is in flight used
// to panic with "concurrent write to websocket connection" because the raw
// frame bypassed omni.Client's writeMu. ClearTools goes through Client.send.
func TestUpdateToolsClearConcurrentWithInterruptNoPanic(t *testing.T) {
	gate := make(chan struct{})
	closed := false
	defer func() {
		if !closed {
			close(gate)
		}
	}()
	session, events, conn := startSlowFakeQwen(t, gate)

	// Put the session into an active response so Interrupt sends response.cancel.
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_1"}})
	waitForResponseInProgress(t, session)

	// With the server not reading, a large write fills the socket buffers and
	// stays in flight, so an Interrupt issued right after it blocks inside the
	// client's write path while UpdateTools(nil) writes concurrently.
	done := make(chan error, 8)
	go func() {
		done <- session.AppendAudio(make([]byte, 12<<20))
		done <- session.Interrupt()
	}()
	go func() {
		for i := 0; i < 5; i++ {
			done <- session.UpdateTools(nil)
		}
	}()
	time.Sleep(200 * time.Millisecond)
	close(gate)
	closed = true

	results := 0
	deadline := time.After(15 * time.Second)
	for results < 7 {
		select {
		case err := <-done:
			if err != nil && err != ErrOmniClosed && session.State() != OmniStateClosed {
				t.Fatalf("concurrent op error: %v", err)
			}
			results++
		case <-deadline:
			t.Fatalf("timeout waiting for concurrent ops (%d/7)", results)
		}
	}
	if session.State() == OmniStateClosed {
		t.Fatalf("session closed by a websocket write panic/failure")
	}

	// The server must see well-formed frames: the explicit tools:[] session.update.
	sawClear := false
	deadline = time.After(3 * time.Second)
	for !sawClear {
		select {
		case ev := <-events:
			if string(ev["type"]) == `"`+omni.EventSessionUpdate+`"` {
				var sess map[string]json.RawMessage
				if json.Unmarshal(ev["session"], &sess) == nil {
					if raw, ok := sess["tools"]; ok && strings.TrimSpace(string(raw)) == "[]" {
						sawClear = true
					}
				}
			}
		case <-deadline:
			t.Fatal("server never received the explicit tools:[] session.update")
		}
	}
}

func waitForResponseInProgress(t *testing.T, session *OmniSession) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		session.mu.RLock()
		active := session.responseInProgress && session.activeResponseID == "resp_1"
		session.mu.RUnlock()
		if active {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("response never became active")
}

// TestUpdateToolsNonEmptyKeepsSessionUpdatedFIFO covers R-B2: a non-empty tool
// refresh must take one session.updated FIFO slot, so the ACK of that frame
// cannot release the next awaited update (turn_detection switch of an image
// turn).
func TestUpdateToolsNonEmptyKeepsSessionUpdatedFIFO(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
	createResp := false
	cfg.TurnDetection.CreateResponse = &createResp
	cfg.Instructions = diaryTestBase
	session, events, conn := startFakeQwenOmniSession(t, cfg)

	// Non-empty tool refresh, then an image turn that awaits its own
	// turn_detection session.updated.
	if err := session.UpdateTools([]omni.Tool{{Type: "function", Name: "self_reminder_create"}}); err != nil {
		t.Fatal(err)
	}
	toolEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	if !strings.Contains(string(toolEv["session"]), "self_reminder_create") {
		t.Fatalf("tool update lost its tool: %s", toolEv["session"])
	}
	errCh := sendQwenTestImage(t, session)
	switchEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	assertSessionUpdateTurnDetectionNull(t, switchEv)

	// Only the tool frame's ACK arrives: it must NOT release the switch waiter.
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	assertNoQwenEvent(t, events)

	// The switch's own ACK releases the waiter and the image turn proceeds.
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_qwen_img"}})
	readRealtimeEvent(t, events, omni.EventInputAudioBufferAppend)
	readRealtimeEvent(t, events, omni.EventInputImageBufferAppend)
	readRealtimeEvent(t, events, omni.EventInputAudioBufferCommit)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventInputAudioBufferCommitted, "item_id": "item_img_1"})
	restoreEv := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	assertSessionUpdateTurnDetectionServerVAD(t, restoreEv, &createResp)
	writeRealtimeEvent(t, conn, map[string]any{"type": omni.EventSessionUpdated, "session": map[string]any{"id": "sess_qwen_img"}})
	itemEv := readRealtimeEvent(t, events, omni.EventConversationItemCreate)
	assertQwenTextOnlyUserItemEvent(t, itemEv)
	readRealtimeEvent(t, events, omni.EventResponseCreate)
	if err := waitQwenImageResult(t, errCh); err != nil {
		t.Fatal(err)
	}
}
