package appserver

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/opus"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

const wsTestTimeout = 30 * time.Second

// Each operation gets its own budget. In particular, codec setup and waiting for
// session callbacks must not eat into the next read's absolute deadline.
type testWSConn struct{ *websocket.Conn }

func (c testWSConn) ReadJSON(v any) error {
	if err := c.SetReadDeadline(time.Now().Add(wsTestTimeout)); err != nil {
		return err
	}
	return c.Conn.ReadJSON(v)
}

func (c testWSConn) ReadMessage() (int, []byte, error) {
	if err := c.SetReadDeadline(time.Now().Add(wsTestTimeout)); err != nil {
		return 0, nil, err
	}
	return c.Conn.ReadMessage()
}

func (c testWSConn) WriteJSON(v any) error {
	if err := c.SetWriteDeadline(time.Now().Add(wsTestTimeout)); err != nil {
		return err
	}
	return c.Conn.WriteJSON(v)
}

func (c testWSConn) WriteMessage(kind int, data []byte) error {
	if err := c.SetWriteDeadline(time.Now().Add(wsTestTimeout)); err != nil {
		return err
	}
	return c.Conn.WriteMessage(kind, data)
}

func awaitSession(t *testing.T, started <-chan *fakeSession) *fakeSession {
	t.Helper()
	timer := time.NewTimer(wsTestTimeout)
	defer timer.Stop()
	select {
	case sess := <-started:
		return sess
	case <-timer.C:
		t.Fatal("timed out waiting for SessionStarter")
		return nil
	}
}

// newTestClient builds a bare wsClient (no socket, no writeLoop) whose
// enqueue calls exercise the queue-full paths. With fill == true the supplied
// writeCh is pre-filled so that the next enqueue has to wait and drop.
func newTestClient(t *testing.T, queueSize int, fill bool) *wsClient {
	t.Helper()
	dl, err := newOpusDownlink()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dl.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := &wsClient{
		ctx:       ctx,
		cancel:    cancel,
		downlink:  dl,
		writeCh:   make(chan wsOutbound, queueSize),
		writeDone: make(chan struct{}),
		sessionID: "sess-test",
		debugf:    func(string, ...any) {},
	}
	for range queueSize {
		if fill {
			c.writeCh <- wsOutbound{msgType: websocket.TextMessage, data: []byte("x")}
		}
	}
	return c
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(wsTestTimeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// drainFrames empties the write queue (without a running writeLoop).
func drainFrames(c *wsClient) []wsOutbound {
	var out []wsOutbound
	for {
		select {
		case f := <-c.writeCh:
			out = append(out, f)
		default:
			return out
		}
	}
}

func ttsStops(frames []wsOutbound) []map[string]any {
	var stops []map[string]any
	for _, f := range frames {
		if f.msgType != websocket.TextMessage {
			continue
		}
		var m map[string]any
		if json.Unmarshal(f.data, &m) != nil {
			continue
		}
		if m["type"] == "tts" && m["state"] == "stop" {
			stops = append(stops, m)
		}
	}
	return stops
}

// A full write queue must never block enqueue forever: audio frames are
// dropped, control frames are dropped after the bounded timeout.
func TestEnqueueDropsWhenWriteQueueFull(t *testing.T) {
	c := newTestClient(t, 1, true) // queue full, nobody draining it

	start := time.Now()
	err := c.enqueue(websocket.BinaryMessage, make([]byte, 40), nil)
	elapsed := time.Since(start)
	if !errors.Is(err, errWSWriteQueueFull) {
		t.Fatalf("audio enqueue error = %v, want errWSWriteQueueFull", err)
	}
	if elapsed < wsControlEnqueueTimeout {
		t.Fatalf("enqueue returned after %v, expected to wait up to %v before dropping", elapsed, wsControlEnqueueTimeout)
	}
	if elapsed > wsControlEnqueueTimeout+2*time.Second {
		t.Fatalf("enqueue blocked for %v; must be bounded", elapsed)
	}

	start = time.Now()
	err = c.enqueue(websocket.TextMessage, []byte(`{"type":"ping"}`), nil)
	if !errors.Is(err, errWSWriteQueueFull) {
		t.Fatalf("text enqueue error = %v, want errWSWriteQueueFull", err)
	}
	if elapsed := time.Since(start); elapsed > wsControlEnqueueTimeout+2*time.Second {
		t.Fatalf("text enqueue blocked for %v; must be bounded", elapsed)
	}

	// The pre-existing frame is untouched: dropped frames never displace queued ones.
	if got := len(c.writeCh); got != 1 {
		t.Fatalf("queue length = %d, want 1", got)
	}
}

// A stalled writer must not block a sender indefinitely, but room freeing up
// within the timeout must still deliver the frame.
func TestEnqueueDeliversWhenQueueDrains(t *testing.T) {
	c := newTestClient(t, 1, true)
	value := map[string]any{"type": "tts", "state": "stop"}
	done := make(chan error, 1)
	go func() { done <- c.sendJSON(value) }()

	// Wait until the sender is parked on the full queue, then free one slot.
	waitFor(t, "sender to park on full queue", func() bool { return len(c.writeCh) == 1 })
	time.Sleep(20 * time.Millisecond)
	<-c.writeCh

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sendJSON after drain: %v", err)
		}
	case <-time.After(wsControlEnqueueTimeout + 2*time.Second):
		t.Fatal("sendJSON did not complete after the queue drained")
	}
	frames := drainFrames(c)
	if len(frames) != 1 || frames[0].msgType != websocket.TextMessage {
		t.Fatalf("frames after drain = %+v", frames)
	}
	var got map[string]any
	if err := json.Unmarshal(frames[0].data, &got); err != nil || got["type"] != "tts" || got["state"] != "stop" {
		t.Fatalf("delivered frame = %s (err=%v)", frames[0].data, err)
	}
}

// Cancelling the client context unblocks a parked enqueue immediately instead
// of waiting for the queue timeout.
func TestEnqueueUnblocksOnCancel(t *testing.T) {
	c := newTestClient(t, 1, true)
	done := make(chan error, 1)
	go func() { done <- c.enqueue(websocket.BinaryMessage, []byte{1, 2, 3}, nil) }()

	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	c.cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("enqueue error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(start); elapsed > wsControlEnqueueTimeout/2 {
			t.Fatalf("enqueue took %v to return after cancel; expected prompt unblock", elapsed)
		}
	case <-time.After(wsControlEnqueueTimeout + time.Second):
		t.Fatal("enqueue stayed blocked after ctx cancel")
	}
}

// TestOnSessionEventNeverBlocksWhenQueueFull drives the session event handler
// with a full queue and nobody draining it. Every event must return within the
// bounded enqueue timeout (never park until shutdown), and a full queue must
// not fail a session callback when delivered through emitEvent
// (transport.LocalTransport.OnEvent) while the connection is alive.
func TestOnSessionEventNeverBlocksWhenQueueFull(t *testing.T) {
	c := newTestClient(t, 1, true)

	events := []transport.Event{
		{Kind: transport.UserTranscript, Text: "hi"},
		{Kind: transport.TTSStart},
		{Kind: transport.SentenceStart, Text: "hello"},
		{Kind: transport.Audio, PCM: opus.Int16ToPCM16LE(make([]int16, 4000)), SampleRate: 24000},
		{Kind: transport.SentenceEnd, Text: "hello"},
		{Kind: transport.TTSStop},
		{Kind: transport.ResponseDone},
		{Kind: transport.Interrupted},
		{Kind: transport.AssistantTranscript, Text: "hello"},
		{Kind: transport.Emotion, Text: "happy"},
		{Kind: transport.ServerError, Text: "boom"},
	}
	// Each event may wait one enqueue timeout for queue room before it is
	// dropped; the point is that it returns (never parks until shutdown).
	bound := wsControlEnqueueTimeout + 300*time.Millisecond
	for _, e := range events {
		// Raw handler: reports the drop as errWSWriteQueueFull. onSessionEvent
		// takes audioMu itself; the caller must not hold it (sync.Mutex is not
		// re-entrant).
		start := time.Now()
		err := c.onSessionEvent(e)
		elapsed := time.Since(start)
		if elapsed > bound {
			t.Fatalf("onSessionEvent(%s) blocked for %v on a full queue (bound %v)", e.Kind, elapsed, bound)
		}
		// Events that emit a frame report the drop as errWSWriteQueueFull.
		// ResponseDone with nothing to stop, and the stop emitted by
		// Interrupted, are coalesced by emitTTSStopOnceLocked which returns nil
		// when the stop is already outstanding or was dropped (its caller
		// treats nil as "stop handled; frontend 2.5s guard covers a drop").
		noReport := e.Kind == transport.ResponseDone || e.Kind == transport.Interrupted
		if !noReport && !errors.Is(err, errWSWriteQueueFull) {
			t.Fatalf("onSessionEvent(%s) = %v, want errWSWriteQueueFull on a full queue", e.Kind, err)
		}
		// Transport-facing wrapper: swallows the drop so a full queue does not
		// kill the session while the connection is alive.
		if err := c.emitEvent(e); err != nil {
			t.Fatalf("emitEvent(%s) = %v, want nil while the connection is alive", e.Kind, err)
		}
	}
}

// TestEmitEventAfterHangup signals the session to stop via a non-nil error
// even though the client context is already cancelled.
func TestEmitEventAfterHangup(t *testing.T) {
	c := newTestClient(t, 4, false)
	c.cancel()
	if err := c.emitEvent(transport.Event{Kind: transport.TTSStart}); err == nil {
		t.Fatal("emitEvent after cancel = nil, want error so the session loop exits")
	}
	if err := c.onSessionEvent(transport.Event{Kind: transport.TTSStart}); !errors.Is(err, context.Canceled) {
		t.Fatalf("onSessionEvent after cancel = %v, want context.Canceled", err)
	}
}

// driveStop feeds an event sequence into a bare client and returns the TTS
// stop frames found in the write queue.
func driveStop(c *wsClient, events ...transport.Event) []map[string]any {
	for _, e := range events {
		_ = c.onSessionEvent(e)
	}
	return ttsStops(drainFrames(c))
}

// Simulates writeLoop draining the queue: the stop is considered delivered
// once writeLoop has written or dropped it, so the next epoch may emit again.
func drainAsWriteLoop(c *wsClient) {
	for _, f := range drainFrames(c) {
		if f.stopEpoch != 0 {
			c.ttsStopDone(f.stopEpoch)
		}
	}
}

// Regression: abort followed by the Interrupted event (and a late TTSStop)
// must deliver exactly one tts:stop.
func TestAbortInterruptedEmitsSingleTTSStop(t *testing.T) {
	c := newTestClient(t, 16, false)

	// An in-flight TTS epoch, as left by TTSStart.
	if err := c.onSessionEvent(transport.Event{Kind: transport.TTSStart}); err != nil {
		t.Fatal(err)
	}
	drainAsWriteLoop(c)

	c.handleAbort()
	if got := len(ttsStops(drainFrames(c))); got != 1 {
		t.Fatalf("after abort: %d tts:stop frames, want 1", got)
	}

	// The session answers the interrupt with Interrupted, then flushes a
	// late TTSStop for the cancelled turn. Both are coalesced into the stop
	// that was already emitted for this epoch.
	stops := driveStop(c,
		transport.Event{Kind: transport.Interrupted},
		transport.Event{Kind: transport.TTSStop},
		transport.Event{Kind: transport.ResponseDone},
	)
	if len(stops) != 0 {
		t.Fatalf("Interrupted/TTSStop after abort emitted %d extra tts:stop frames: %v", len(stops), stops)
	}
}

// Regression: an Interrupted event with no preceding abort (server VAD
// barge-in, failed response) must still emit one tts:stop.
func TestInterruptedEmitsTTSStop(t *testing.T) {
	c := newTestClient(t, 16, false)
	if err := c.onSessionEvent(transport.Event{Kind: transport.TTSStart}); err != nil {
		t.Fatal(err)
	}
	drainAsWriteLoop(c)

	stops := driveStop(c,
		transport.Event{Kind: transport.Interrupted},
		transport.Event{Kind: transport.TTSStop},
	)
	if len(stops) != 1 {
		t.Fatalf("Interrupted produced %d tts:stop frames, want 1: %v", len(stops), stops)
	}
	if stops[0]["session_id"] != "sess-test" {
		t.Fatalf("tts:stop session_id = %v, want sess-test", stops[0]["session_id"])
	}

	// A second Interrupted in the same epoch (before writeLoop delivered the
	// first stop) must not queue another one.
	if err := c.onSessionEvent(transport.Event{Kind: transport.Interrupted}); err != nil {
		t.Fatal(err)
	}
	if extra := ttsStops(drainFrames(c)); len(extra) != 0 {
		t.Fatalf("duplicate Interrupted queued %d more tts:stop frames", len(extra))
	}
}

// After the stop was delivered and a new utterance started, abort must be
// able to emit a new tts:stop.
func TestTTSStopReEmitsForNextEpoch(t *testing.T) {
	c := newTestClient(t, 16, false)

	// Epoch 1: normal turn that ends with TTSStop.
	for _, e := range []transport.Event{
		{Kind: transport.TTSStart},
		{Kind: transport.SentenceStart, Text: "a"},
		{Kind: transport.SentenceEnd, Text: "a"},
		{Kind: transport.Audio, PCM: opus.Int16ToPCM16LE(make([]int16, 480)), SampleRate: 24000},
		{Kind: transport.TTSStop},
	} {
		if err := c.onSessionEvent(e); err != nil {
			t.Fatalf("%s: %v", e.Kind, err)
		}
	}
	if got := len(ttsStops(drainFrames(c))); got != 1 {
		t.Fatalf("epoch 1 TTSStop: %d tts:stop frames, want 1", got)
	}

	// A TTSStop with no active TTS (e.g. a cancelled external-TTS turn) must
	// not emit a second stop for the epoch.
	if err := c.onSessionEvent(transport.Event{Kind: transport.TTSStop}); err != nil {
		t.Fatal(err)
	}
	if got := len(ttsStops(drainFrames(c))); got != 0 {
		t.Fatalf("inactive TTSStop emitted %d tts:stop frames, want 0", got)
	}

	// Epoch 2: TTSStart, delivered, then abort → a fresh tts:stop.
	if err := c.onSessionEvent(transport.Event{Kind: transport.TTSStart}); err != nil {
		t.Fatal(err)
	}
	drainAsWriteLoop(c)
	c.handleAbort()
	if got := len(ttsStops(drainFrames(c))); got != 1 {
		t.Fatalf("epoch 2 abort: %d tts:stop frames, want 1", got)
	}
}

// Text-only replies have no TTSStart/Audio; they still end with a single stop.
func TestTextOnlyResponseEmitsSingleStop(t *testing.T) {
	c := newTestClient(t, 16, false)
	stops := driveStop(c,
		transport.Event{Kind: transport.SentenceStart, Text: "only text"},
		transport.Event{Kind: transport.ResponseDone},
		transport.Event{Kind: transport.TTSStop},
	)
	if len(stops) != 1 {
		t.Fatalf("text-only response produced %d tts:stop frames, want 1", len(stops))
	}
}

// End-to-end over a real socket: abort during an in-flight TTS extends the
// session with Interrupted + late TTSStop; the client must see exactly one
// tts:stop frame. Then a second abort emits a fresh one.
func TestWSAbortDuringTTSGetsExactlyOneStop(t *testing.T) {
	started := make(chan *fakeSession, 4)
	h, err := NewHandler(Options{
		SessionStarter: func(_ context.Context, _ SessionRequest, out transport.ServerTransport) (Session, error) {
			fs := newFakeSession(out)
			started <- fs
			return fs, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	ts := httptest.NewServer(h)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/xiaozhi/v1?device-id=02:41:4D:41:44:01&client-id=test&agent-id=local&protocol-version=1"
	socket, _, err := websocket.DefaultDialer.DialContext(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial: %v", err)
	}
	conn := testWSConn{socket}
	defer conn.Close()
	if err := conn.WriteJSON(map[string]any{"type": "hello", "device_id": "02:41:4D:41:44:01", "agent_id": "local"}); err != nil {
		t.Fatal(err)
	}
	var hello map[string]any
	if err := conn.ReadJSON(&hello); err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if hello["type"] != "hello" {
		t.Fatalf("unexpected hello: %v", hello)
	}
	sess := awaitSession(t, started)

	// Put the session into the middle of a TTS utterance: tts:start, two opus
	// frames of audio, then sentence_end as a marker.
	if err := sess.out.SendTtsStart(); err != nil {
		t.Fatal(err)
	}

	// Read until the tts:start has arrived, counting audio frames.
	audioFrames := 0
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read downlink: %v", err)
		}
		if mt == websocket.BinaryMessage {
			audioFrames++
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if m["type"] == "tts" && m["state"] == "start" {
			break
		}
	}
	pcm24k := make([]int16, 2400) // 100ms @ 24kHz -> one 60ms + one padded 60ms opus frame
	for i := range pcm24k {
		pcm24k[i] = int16(9000 * math.Sin(2*math.Pi*520*float64(i)/24000))
	}
	if err := sess.out.SendAudio(opus.Int16ToPCM16LE(pcm24k)); err != nil {
		t.Fatal(err)
	}
	if err := sess.out.SendSentenceEnd("hi"); err != nil {
		t.Fatal(err)
	}
	// Read until sentence_end arrives (it is queued after the two audio frames),
	// so the utterance is fully in flight.
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read downlink: %v", err)
		}
		if mt == websocket.BinaryMessage {
			audioFrames++
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if m["type"] == "tts" && m["state"] == "sentence_end" {
			break
		}
	}
	if audioFrames == 0 {
		t.Fatal("expected at least one downlink audio frame before abort")
	}

	// Abort mid-utterance; the session emits Interrupted and a late TTSStop.
	if err := conn.WriteJSON(map[string]any{"type": "abort"}); err != nil {
		t.Fatal(err)
	}
	// Wait until the server processed the abort.
	deadline := time.Now().Add(wsTestTimeout)
	for {
		sess.mu.Lock()
		n := sess.interrupts
		sess.mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("abort did not reach the session Interrupt")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := sess.out.Emit(transport.Event{Kind: transport.Interrupted}); err != nil {
		t.Fatal(err)
	}
	if err := sess.out.SendTtsStop(); err != nil {
		t.Fatal(err)
	}
	// Marker frame: arrival proves all previous frames were processed.
	if err := sess.out.Emit(transport.Event{Kind: transport.Emotion, Text: "happy"}); err != nil {
		t.Fatal(err)
	}

	stops := 0
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read downlink after abort: %v", err)
		}
		if mt == websocket.BinaryMessage {
			continue // stale audio is discarded by the frontend; ignore
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if m["type"] == "tts" && m["state"] == "stop" {
			stops++
		}
		if m["type"] == "llm" {
			if text, hasText := m["text"].(string); !hasText || text == "" {
				break
			}
		}
	}
	if stops != 1 {
		t.Fatalf("abort + Interrupted + TTSStop produced %d tts:stop frames, want exactly 1", stops)
	}

	// A later, idle abort must emit a fresh tts:stop (no TTS active now).
	if err := conn.WriteJSON(map[string]any{"type": "abort"}); err != nil {
		t.Fatal(err)
	}
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read downlink after idle abort: %v", err)
		}
		if mt == websocket.BinaryMessage {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if m["type"] == "tts" && m["state"] == "stop" {
			break
		}
	}
}

func TestResumeTextCursorAndDiscardOldSession(t *testing.T) {
	c := newTestClient(t, 16, false)
	var sessions []*fakeSession
	h, err := NewHandler(Options{SessionStarter: func(_ context.Context, req SessionRequest, out transport.ServerTransport) (Session, error) {
		if req.SessionID != "timeline" {
			t.Fatalf("lost timeline: %q", req.SessionID)
		}
		session := newFakeSession(out)
		sessions = append(sessions, session)
		return session, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	c.handler = h
	defer c.closeSession()
	c.handleHello(wsInbound{SessionID: "timeline", TextCursor: 11})
	read := func(kind string, cursor int) {
		t.Helper()
		var frame struct {
			Type   string `json:"type"`
			Cursor int    `json:"text_cursor"`
			SID    string `json:"session_id"`
		}
		select {
		case msg := <-c.writeCh:
			if json.Unmarshal(msg.data, &frame) != nil || frame.Type != kind || frame.Cursor != cursor || frame.SID != "timeline" {
				t.Fatalf("unexpected %s", msg.data)
			}
		case <-time.After(time.Second):
			t.Fatal("missing frame")
		}
	}
	read("hello", 11)
	if err := sessions[0].out.Emit(transport.Event{Kind: transport.UserTranscript, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	read("stt", 12)
	if err := c.startFreshSession(); err != nil {
		t.Fatal(err)
	}
	if err := sessions[0].out.Emit(transport.Event{Kind: transport.SentenceStart, Text: "late"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("old session callback: %v", err)
	}
	if err := sessions[1].out.Emit(transport.Event{Kind: transport.SentenceStart, Text: "next"}); err != nil {
		t.Fatal(err)
	}
	read("tts", 13)
}

func TestBargeInSealsOldAudioAndKeepsInput(t *testing.T) {
	c := newTestClient(t, 20, false)
	if err := c.sendBinary([]byte{1}); err != nil {
		t.Fatal(err)
	}
	c.handleAbort()
	frames := drainFrames(c)
	stops := ttsStops(frames)
	if len(frames) != 2 || frames[0].playback == c.playback.Load() || len(stops) != 1 || stops[0]["interrupted"] != true {
		t.Fatal("abort did not invalidate queued playback")
	}
	for _, event := range []transport.Event{
		{Kind: transport.Audio, PCM: make([]byte, 1920), SampleRate: 16000},
		{Kind: transport.UserTranscript, Text: "new turn"},
		{Kind: transport.TTSStart},
		{Kind: transport.Audio, PCM: make([]byte, 3840), SampleRate: 16000},
	} {
		if err := c.onSessionEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	frames = drainFrames(c)
	if len(frames) < 3 || !strings.Contains(string(frames[0].data), "new turn") || frames[2].msgType != websocket.BinaryMessage || frames[2].playback != c.playback.Load() {
		t.Fatal("late audio leaked or next turn was lost")
	}
}

func TestTextOnlyAfterInterruptionGetsItsOwnStop(t *testing.T) {
	c := newTestClient(t, 8, false)
	c.handleAbort()
	drainFrames(c)
	for _, event := range []transport.Event{
		{Kind: transport.SentenceStart, Text: "new text"},
		{Kind: transport.Audio, PCM: make([]byte, 3840), SampleRate: 16000},
		{Kind: transport.ResponseDone},
	} {
		if err := c.onSessionEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	frames := drainFrames(c)
	stops := ttsStops(frames)
	if len(frames) != 2 || len(stops) != 1 || stops[0]["interrupted"] != false {
		t.Fatal("text-only response lost its stop or replayed audio")
	}
}

// The peer can read the final stop and send abort before writeLoop gets
// audioMu back to acknowledge the previous write.
func TestIdleAbortBeforePreviousStopWriteCompletion(t *testing.T) {
	c := newTestClient(t, 8, false)
	for _, kind := range []transport.Kind{transport.TTSStart, transport.TTSStop} {
		if err := c.onSessionEvent(transport.Event{Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	first := drainFrames(c)
	if len(first) != 2 || first[1].stopEpoch == 0 {
		t.Fatal("missing initial stop")
	}

	c.handleAbort()
	next := drainFrames(c)
	stops := ttsStops(next)
	if len(next) != 1 || len(stops) != 1 || stops[0]["interrupted"] != true {
		t.Fatal("idle abort did not receive its own stop")
	}
	c.ttsStopDone(first[1].stopEpoch)
	if next[0].stopEpoch == 0 || c.ttsStopOutstanding != next[0].stopEpoch {
		t.Fatal("previous write completion cleared the abort stop")
	}
	c.ttsStopDone(next[0].stopEpoch)
	if len(driveStop(c, transport.Event{Kind: transport.Interrupted}, transport.Event{Kind: transport.TTSStop})) != 0 {
		t.Fatal("late callbacks duplicated the abort stop")
	}
}

func TestScreenLookIsolatedPerTapAndAbort(t *testing.T) {
	c := newTestClient(t, 32, false)
	var sessions []*fakeSession
	var requests []SessionRequest
	h, err := NewHandler(Options{SessionStarter: func(_ context.Context, req SessionRequest, out transport.ServerTransport) (Session, error) {
		requests = append(requests, req)
		s := newFakeSession(out)
		sessions = append(sessions, s)
		return s, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	c.handler = h
	defer c.closeSession()
	c.handleHello(wsInbound{SessionID: "timeline"})
	var look wsInbound
	if err := json.Unmarshal([]byte(`{"type":"image","image_data":"YQ==","text":"one","screen_look":true}`), &look); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		c.handleClientImage(look)
		if len(sessions) != i+1 || !requests[i].ScreenLook || requests[i].MCP != nil || !isClosed(sessions[i-1].Done()) {
			t.Fatalf("tap %d did not rotate into a tool-free session", i)
		}
		c.handleVideoFrame("Yg==")
		c.handleBinary([]byte{1})
		if s := sessions[i]; len(s.images) != 1 || len(s.audio) != 0 || string(s.images[0]) != "a" {
			t.Fatal("unexpected media in L1")
		}
	}
	c.handleClientText(wsInbound{Text: "next"})
	if len(sessions) != 4 || requests[3].ScreenLook || !isClosed(sessions[2].Done()) {
		t.Fatal("ordinary turn reused L1")
	}
	c.releaseWriter = func() {}
	end := []byte(`{"type":"abort","reason":"screen_look_end"}`)
	if !c.handleText(end) || c.currentSession() != sessions[3] || isClosed(sessions[3].Done()) {
		t.Fatal("late stage cleanup closed the next conversation")
	}
	c.handleClientImage(look)
	if !c.handleText(end) || c.currentSession() != nil || !isClosed(sessions[4].Done()) {
		t.Fatal("completed screen turn was retained")
	}
	c.handleClientImage(look)
	c.handleAbort()
	if c.currentSession() != nil || !isClosed(sessions[5].Done()) {
		t.Fatal("abort retained L1")
	}
}
