package session

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// holdWriteConn wraps a net.Conn: once the test enables holding, the next
// WebSocket frame write blocks inside Write until release is closed, so the
// caller's write is in flight.
type holdWriteConn struct {
	net.Conn
	mu      sync.Mutex
	once    sync.Once
	entered chan struct{}
	release chan struct{}
	hold    bool
}

func (c *holdWriteConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	hold := c.hold
	entered, release := c.entered, c.release
	c.mu.Unlock()
	if hold && len(b) > 0 && b[0] != 'G' { // skip the HTTP GET upgrade line
		c.once.Do(func() {
			close(entered)
			<-release
		})
	}
	return c.Conn.Write(b)
}

// TestUpdateToolsClearConcurrentWithInterruptNoPanic is the R-B1 regression:
// clearing tools while another frame's write (response.cancel from Interrupt)
// is in flight used to panic with "concurrent write to websocket connection"
// because the raw clear frame bypassed omni.Client's writeMu. ClearTools goes
// through Client.send and therefore waits for the writer.
func TestUpdateToolsClearConcurrentWithInterruptNoPanic(t *testing.T) {
	up := newFakeRealtimeUpstream(t)
	var mu sync.Mutex
	var held *holdWriteConn
	dialer := &websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			h := &holdWriteConn{Conn: c, entered: make(chan struct{}), release: make(chan struct{})}
			mu.Lock()
			held = h
			mu.Unlock()
			return h, nil
		},
	}
	cfg := omni.DefaultQwenSessionConfig(false, "longanlingxin", "")
	session, err := NewOmniSession(OmniSessionConfig{
		Session: cfg,
		Upstream: omni.ClientConfig{
			URL:     up.url() + "/api-ws/v1/realtime",
			Model:   "qwen3.8-omni-flash-realtime",
			Dialect: omni.DialectQwen,
			Dialer:  dialer,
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
	var conn *websocket.Conn
	select {
	case conn = <-up.connCh:
	case err := <-started:
		t.Fatalf("Start failed: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no realtime connection")
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionCreated})
	readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	if err := <-started; err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitOmniState(t, session, OmniStateReady)

	// From now on, hold the next frame write (the response.cancel of Interrupt).
	mu.Lock()
	nextEntered := make(chan struct{})
	nextRelease := make(chan struct{})
	h := held
	mu.Unlock()
	h.mu.Lock()
	h.entered = nextEntered
	h.release = nextRelease
	h.hold = true
	h.mu.Unlock()

	// Put the session into an active response so Interrupt sends response.cancel.
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_1"}})
	waitForResponseInProgress(t, session)

	interruptDone := make(chan error, 1)
	go func() { interruptDone <- session.Interrupt() }()
	select {
	case <-nextEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("response.cancel write never started")
	}
	// While the cancel write is in flight, clear the tools. With ClearTools on
	// the client's writeMu path this waits; with a second (raw) writer it
	// panics ("concurrent write to websocket connection").
	clearDone := make(chan error, 1)
	go func() { clearDone <- session.UpdateTools(nil) }()
	time.Sleep(100 * time.Millisecond) // give a buggy raw writer time to collide
	close(nextRelease)
	if err := <-interruptDone; err != nil && err != ErrOmniClosed {
		t.Fatalf("Interrupt: %v", err)
	}
	if err := <-clearDone; err != nil && err != ErrOmniClosed {
		t.Fatalf("UpdateTools(nil): %v", err)
	}
	if session.State() == OmniStateClosed {
		t.Fatal("session closed by a websocket write panic/failure")
	}

	// The explicit tools:[] frame must be on the wire, well-formed.
	sawClear := false
	deadline := time.After(3 * time.Second)
	for !sawClear {
		select {
		case ev := <-up.events:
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

// TestUpdateToolsClearMatchesClientSendFrameShape pins the wire shape of the
// clear frame produced through UpdateTools(nil) (it must be exactly
// {"type":"session.update","session":{"tools":[]}}).
func TestUpdateToolsClearMatchesClientSendFrameShape(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(true, "", "")
	session, events, _ := startFakeQwenOmniSession(t, cfg)
	if err := session.UpdateTools(nil); err != nil {
		t.Fatal(err)
	}
	ev := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	for k := range ev {
		if k != "type" && k != "session" && k != "event_id" {
			t.Fatalf("clear frame has unexpected top-level key %q: %v", k, ev)
		}
	}
	var sess map[string]json.RawMessage
	if err := json.Unmarshal(ev["session"], &sess); err != nil {
		t.Fatal(err)
	}
	if len(sess) != 1 || strings.TrimSpace(string(sess["tools"])) != "[]" {
		t.Fatalf("clear frame session = %s, want {\"tools\":[]}", ev["session"])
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
