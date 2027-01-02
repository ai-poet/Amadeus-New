package appserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/opus"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

const (
	wsWriteQueueSize = 256
	wsWriteTimeout   = 15 * time.Second
	// wsControlEnqueueTimeout bounds how long a short control frame (text,
	// ping/pong, close, ...) waits for room in a full write queue before it is
	// dropped. Audio frames and "tts:stop" are never queued (see enqueue).
	wsControlEnqueueTimeout = 500 * time.Millisecond
	wsReadLimitBytes        = 4 << 20 // 4 MiB (video_frame / image payloads)
)

// errWSWriteQueueFull is returned by enqueue (and so by sendJSON/sendBinary)
// when a frame cannot be handed to writeLoop. Session event callbacks treat any
// emit error as fatal for the session (transport.LocalTransport -> ChatSession
// fails and cancels), so callers must not propagate this error from a full
// queue while the connection is still alive.
var errWSWriteQueueFull = errors.New("appserver: ws write queue full")

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  8192,
	WriteBufferSize: 8192,
	CheckOrigin: func(*http.Request) bool {
		// Server listens on loopback only; allow WebView and local origins.
		return true
	},
}

type wsOutbound struct {
	msgType int
	data    []byte
	done    chan struct{}
	// stopEpoch links a coalesced tts:stop frame to ttsStopOutstanding so
	// writeLoop (or a drop) can clear it.
	stopEpoch uint64
	playback  uint64
}

type wsClient struct {
	writerTicket    string
	writerPrincipal [32]byte
	releaseWriter   func()
	handler         *Handler
	conn            *websocket.Conn

	// ctx is cancelled by shutdown (before closeSession) and by writeLoop when
	// the connection dies. Every enqueue is bounded by ctx and
	// wsControlEnqueueTimeout, so neither a dead connection nor a stalled
	// reader can block a sender.
	ctx    context.Context
	cancel context.CancelFunc

	queryDeviceID string
	queryClientID string
	queryAgentID  string

	dec      *opus.Decoder
	downlink *opusDownlink

	writeCh   chan wsOutbound
	writeDone chan struct{}
	closeOnce sync.Once

	sessMu     sync.Mutex
	sess       Session
	screenLook bool
	sessionID  string
	agentID    string
	deviceID   string
	listen     string

	// Per-connection WebView MCP bridge + composite MCP client (DEEP-03).
	memoryConnection string
	mcpPeer          *wsMCPPeer
	mcpClient        *mcp.Client
	mcpClientClose   func()

	// audioMu serializes downlink opus framing and event ordering across
	// realtime and TTS callbacks.
	audioMu sync.Mutex
	// Retire callbacks when the upstream session changes, even if its
	// logical timeline and WebSocket stay the same.
	sessionEpoch uint64
	playback     atomic.Uint64
	interrupted  bool
	discardAudio bool
	textCursor   uint64
	lastEmotion  string
	ttsActive    bool
	sawTextOnly  bool
	// ttsStopOutstanding is the epoch of the tts:stop frame currently queued
	// (or dropped while the connection is still alive) and 0 when no stop is
	// outstanding. A new tts:start bumps the epoch, which supersedes any older
	// stop. Stops are coalesced: the frontend only needs one stop to leave its
	// aborted state. Guarded by audioMu.
	ttsStopOutstanding uint64
	// ttsEpoch increments on every tts:start (and on the first stop) so a
	// delayed write completion cannot clear a newer stop. Guarded by audioMu.
	ttsEpoch uint64
	// stopEmittedEpoch is the ttsEpoch for which a tts:stop was already emitted.
	// Unlike ttsStopOutstanding (which writeLoop clears once the frame is on
	// the socket), this survives the write: the Interrupted/TTSStop events that
	// follow an abort in the same utterance must not emit a second stop.
	// Cleared by TTSStart. Guarded by audioMu.
	stopEmittedEpoch uint64

	// Only a fixed reason code may reach the debug hook.
	debugf func(reason string, _ ...any)

	// sessionEndedAt marks the last time the upstream session ended (idle
	// close, backend switch, fatal error). A server socket that dies while
	// no session is running is the app closing or reloading the page, not a
	// failed handshake; lateSessionClose suppresses the noisy handshake
	// error the browser would otherwise show as 401 / bad handshake.
	sessMetaMu      sync.Mutex
	sessionEndedAt  time.Time
	sessionEndedWhy string
}

type wsAudioParams struct {
	Format        string `json:"format"`
	SampleRate    int    `json:"sample_rate"`
	Channels      int    `json:"channels"`
	FrameDuration int    `json:"frame_duration"`
}

type wsInbound struct {
	Type        string `json:"type"`
	DeviceID    string `json:"device_id"`
	ClientType  string `json:"client_type"`
	SessionID   string `json:"session_id"`
	TextCursor  uint64 `json:"text_cursor"`
	AgentID     string `json:"agent_id"`
	AgentIDAlt  string `json:"agentId"`
	ListenMode  string `json:"listen_mode"`
	State       string `json:"state"`
	Mode        string `json:"mode"`
	Text        string `json:"text"`
	Stage       string `json:"stage"`
	Silent      bool   `json:"silent"`
	ScreenLook  bool   `json:"screen_look"`
	SuppressTTS bool   `json:"suppress_tts"`
	Reason      string `json:"reason"`
	Image       string `json:"image"`
	ImageData   string `json:"image_data"`
	ImageURL    string `json:"image_url"`
	ImageFormat string `json:"image_format"`
	Features    struct {
		MCP bool `json:"mcp"`
	} `json:"features"`
	Payload json.RawMessage `json:"payload"`
}

type imageSenderSession interface {
	SendImage(ctx context.Context, dataURL, prompt string, textOnly bool) error
}

type audioCommitSession interface {
	CommitAudio(ctx context.Context) error
}

func (h *Handler) handleWS(w http.ResponseWriter, r *http.Request) {
	h.connMu.Lock()
	if h.closed {
		h.connMu.Unlock()
		http.Error(w, "server closing", http.StatusServiceUnavailable)
		return
	}
	h.connMu.Unlock()

	dec, err := opus.NewDecoder(opusSampleRate)
	if err != nil {
		http.Error(w, "opus decoder unavailable", http.StatusInternalServerError)
		return
	}
	downlink, err := newOpusDownlink()
	if err != nil {
		_ = dec.Close()
		http.Error(w, "opus encoder unavailable", http.StatusInternalServerError)
		return
	}

	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		_ = dec.Close()
		_ = downlink.Close()
		return
	}
	conn.SetReadLimit(wsReadLimitBytes)

	q := r.URL.Query()
	ctx, cancel := context.WithCancel(context.Background())
	client := &wsClient{
		handler:         h,
		writerPrincipal: writerPrincipal(r),
		writerTicket:    q.Get("writer_ticket"),
		conn:            conn,
		ctx:             ctx,
		cancel:          cancel,
		queryDeviceID:   strings.TrimSpace(q.Get("device-id")),
		queryClientID:   strings.TrimSpace(q.Get("client-id")),
		queryAgentID:    strings.TrimSpace(q.Get("agent-id")),
		dec:             dec,
		downlink:        downlink,
		writeCh:         make(chan wsOutbound, wsWriteQueueSize),
		writeDone:       make(chan struct{}),
		agentID:         localAgentID,
		lastEmotion:     "neutral",
		debugf:          func(reason string, _ ...any) { diag.Debug("ws", reason) },
	}
	client.mcpPeer = newWSMCPPeer(func(payload json.RawMessage) error {
		return client.sendJSON(map[string]any{
			"type":       "mcp",
			"session_id": client.currentSessionID(),
			"payload":    payload,
		})
	}, nil)
	var bindMemory func(context.Context) context.Context
	if h.opts.BindMemory != nil {
		client.memoryConnection = uuid.NewString()
		bindMemory = h.opts.BindMemory(client.memoryConnection)
	}
	client.mcpClient, client.mcpClientClose = newCompositeMCPClient(h.opts.SessionOptions.MCP, client.mcpPeer, bindMemory)

	h.connMu.Lock()
	if h.closed {
		h.connMu.Unlock()
		client.shutdown()
		return
	}
	h.conns[client] = struct{}{}
	h.connMu.Unlock()

	go client.writeLoop()
	defer func() {
		h.connMu.Lock()
		delete(h.conns, client)
		h.connMu.Unlock()
		client.shutdown()
	}()

	client.readLoop()
	if client.releaseWriter != nil {
		client.releaseWriter()
	}
}

// lateSessionClose reports whether a write error means the peer simply left
// or the session had already ended (idle close, backend switch, restart)
// rather than a failed handshake. Only that short window after an upstream
// session ended qualifies: a write error with a healthy session running must
// still surface so the page reconnects.
func (c *wsClient) lateSessionClose() bool {
	c.sessMetaMu.Lock()
	endedAt := c.sessionEndedAt
	c.sessMetaMu.Unlock()
	return !endedAt.IsZero() && time.Since(endedAt) < 30*time.Second
}

func (c *wsClient) markSessionEnded(reason string) {
	c.sessMetaMu.Lock()
	c.sessionEndedAt = time.Now()
	c.sessionEndedWhy = reason
	c.sessMetaMu.Unlock()
}

func (c *wsClient) shutdown() {
	c.closeOnce.Do(func() {
		c.cancel()
		if c.mcpPeer != nil {
			c.mcpPeer.Close()
		}
		c.closeSession()
		if c.mcpClientClose != nil {
			c.mcpClientClose()
		}
		_ = c.conn.Close()
		<-c.writeDone
		c.audioMu.Lock()
		_ = c.downlink.Close()
		c.audioMu.Unlock()
		_ = c.dec.Close()
	})
}

func (c *wsClient) writeLoop() {
	// Unblock anyone still waiting in enqueue before signalling writeDone.
	defer func() {
		c.cancel()
		close(c.writeDone)
	}()
	for {
		select {
		case <-c.ctx.Done():
			return
		case frame := <-c.writeCh:
			if frame.msgType == websocket.BinaryMessage && frame.playback != c.playback.Load() {
				continue
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
			err := c.conn.WriteMessage(frame.msgType, frame.data)
			if frame.stopEpoch != 0 {
				c.ttsStopDone(frame.stopEpoch)
			}
			if frame.done != nil {
				close(frame.done)
			}
			if err != nil {
				// A harmless close must not surface as a handshake failure:
				// the client already went away (page reload, app quit, or a
				// session that ended and is being recreated).
				if c.lateSessionClose() {
					_ = c.conn.WriteControl(websocket.CloseMessage,
						websocket.FormatCloseMessage(websocket.CloseNormalClosure, "session ended"),
						time.Now().Add(time.Second))
				}
				c.cancel()
				_ = c.conn.Close()
				return
			}
		}
	}
}

func (c *wsClient) sendJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.enqueue(websocket.TextMessage, raw, nil)
}

func (c *wsClient) sendBinary(data []byte) error {
	buf := make([]byte, len(data))
	copy(buf, data)
	return c.enqueueOutbound(wsOutbound{msgType: websocket.BinaryMessage, data: buf, playback: c.playback.Load()})
}

func (c *wsClient) tryWrite(m wsOutbound) bool {
	if c.writeCh == nil {
		return false
	}
	select {
	case c.writeCh <- m:
		return true
	default:
		return false
	}
}

// enqueue hands a frame to writeLoop without ever blocking indefinitely: a
// disconnected client or a stalled connection (e.g. the WebView stopped
// reading after audio was interrupted) must not wedge the session's
// outputLoop / TTS goroutines, closeSession or Server.Shutdown.
//
//   - Audio frames (BinaryMessage) are accepted immediately when there is
//     room, otherwise they wait at most wsControlEnqueueTimeout and are then
//     dropped: stale playback audio is worthless and the frontend discards it
//     anyway.
//   - Text/close control frames (tts/llm/stt/ping/pong/close) wait at most
//     wsControlEnqueueTimeout; fire-and-forget frames are then dropped with
//     errWSWriteQueueFull (logged at debug level) instead of blocking.
//
// Either way the wait is bounded even if ctx is never cancelled.
func (c *wsClient) enqueue(msgType int, data []byte, done chan struct{}) error {
	return c.enqueueOutbound(wsOutbound{msgType: msgType, data: data, done: done})
}

func (c *wsClient) enqueueOutbound(m wsOutbound) error {
	// Fast path: room is available or the client is already closed.
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	default:
	}
	if c.tryWrite(m) {
		return nil
	}
	// Queue is full: wait (bounded) for writeLoop to drain it or for ctx to
	// be cancelled. Drop the frame if neither happens in time.
	timer := time.NewTimer(wsControlEnqueueTimeout)
	defer timer.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-timer.C:
			// Queue still full after the timeout: drop the frame.
			c.logReason("write_queue_full")
			if m.stopEpoch != 0 {
				// The connection is still alive; keep coalescing tts:stop so the next
				// caller does not try again on every event. Callers of enqueueOutbound
				// (emitTTSStopOnceLocked / handleAbort) hold audioMu, so clear the flag
				// inline instead of calling ttsStopDone (which would re-lock audioMu).
				if c.ttsStopOutstanding == m.stopEpoch {
					c.ttsStopOutstanding = 0
				}
			}
			return errWSWriteQueueFull
		default:
		}
		if c.tryWrite(m) {
			return nil
		}
	}
}

func (c *wsClient) logReason(reason string) {
	if c.debugf != nil {
		c.debugf(reason)
	}
}

// emitTTSStopOnce emits at most one {"type":"tts","state":"stop"} per TTS
// epoch: handleAbort, an Interrupted event and the TTSStop/ResponseDone events
// that may follow them all share the same obligation. The stop stays
// outstanding until writeLoop has written it to the socket (ttsStopDone) or a
// new tts:start supersedes it, so concurrent/repeated callers never queue more
// than one frame. A nil error means the stop was already queued/sent, has just
// been handed to writeLoop, or was dropped because the queue stayed full (the
// frontend's 2.5s guard still applies). Must be called with c.audioMu held.
func (c *wsClient) emitTTSStopOnceLocked() error {
	if c.ttsStopOutstanding != 0 || (c.stopEmittedEpoch != 0 && c.stopEmittedEpoch == c.ttsEpoch) {
		return nil
	}
	if err := c.ctx.Err(); err != nil {
		return err
	}
	c.ttsEpoch++
	epoch := c.ttsEpoch
	c.ttsStopOutstanding = epoch
	c.stopEmittedEpoch = epoch
	sid := c.currentSessionID()

	raw, err := json.Marshal(map[string]any{
		"interrupted": c.interrupted,
		"type":        "tts",
		"state":       "stop",
		"session_id":  sid,
	})
	if err != nil {
		c.ttsStopOutstanding = 0
		return err
	}
	if err := c.enqueueOutbound(wsOutbound{msgType: websocket.TextMessage, data: raw, stopEpoch: epoch}); err != nil && !errors.Is(err, errWSWriteQueueFull) {
		return err
	}
	return nil
}

// ttsStopDone clears the outstanding stop once writeLoop has written the frame,
// so a later abort can emit again. Epochs superseded by a newer tts:start no
// longer match and are ignored. Only called from writeLoop (outside audioMu);
// callers that already hold audioMu clear c.ttsStopOutstanding inline.
func (c *wsClient) ttsStopDone(epoch uint64) {
	c.audioMu.Lock()
	if c.ttsStopOutstanding == epoch {
		c.ttsStopOutstanding = 0
	}
	c.audioMu.Unlock()
}

func (c *wsClient) sendCloseAndWait(code int, reason string) {
	msg := websocket.FormatCloseMessage(code, truncateUTF8(reason, 120))
	done := make(chan struct{})
	if err := c.enqueue(websocket.CloseMessage, msg, done); err != nil {
		return
	}
	select {
	case <-done:
	case <-c.ctx.Done():
	case <-time.After(time.Second):
	}
}

func (c *wsClient) readLoop() {
	for {
		msgType, payload, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		if c.ctx.Err() != nil {
			return
		}
		switch msgType {
		case websocket.BinaryMessage:
			c.handleBinary(payload)
		case websocket.TextMessage:
			if !c.handleText(payload) {
				return
			}
		}
	}
}

func (c *wsClient) handleBinary(frame []byte) {
	if len(frame) == 0 || c.inScreenLook() {
		return
	}
	sess := c.currentSession()
	if sess == nil {
		return
	}
	samples, err := c.dec.Decode(frame)
	if err != nil || len(samples) == 0 {
		return
	}
	_ = sess.AppendAudio(opus.Int16ToPCM16LE(samples))
}

func (c *wsClient) handleText(raw []byte) bool {
	var msg wsInbound
	if err := json.Unmarshal(raw, &msg); err != nil {
		return true
	}

	if msg.Type != "hello" && c.releaseWriter == nil && msg.Type != "ping" {
		return false
	}
	switch msg.Type {
	case "hello":
		if c.releaseWriter != nil {
			return false
		}
		if msg.TextCursor >= 1<<53-1 || msg.TextCursor > 0 && strings.TrimSpace(msg.SessionID) == "" {
			return false
		}
		if strings.TrimSpace(msg.SessionID) == "" {
			msg.SessionID = uuid.NewString()
		}
		release, ok := c.handler.writers.claim(strings.TrimSpace(msg.SessionID), c.writerTicket, c.writerPrincipal, c.conn, c.cancel)
		if !ok {
			return false
		}
		c.releaseWriter = release
		c.handleHello(msg)
	case "listen":
		c.handleListen(msg)
	case "text":
		c.handleClientText(msg)
	case "image":
		c.handleClientImage(msg)
	case "abort":
		// Release a completed one-shot turn without interrupting any newer
		// regular conversation or emitting a spurious TTS stop.
		if msg.Reason == "screen_look_end" {
			if c.inScreenLook() {
				c.closeSession()
			}
		} else {
			c.handleAbort()
		}
	case "video_control":
		if sess := c.currentSession(); sess != nil && msg.State != "" {
			sess.HandleVideoControl(msg.State)
		}
	case "video_frame":
		c.handleVideoFrame(msg.Image)
	case "ping":
		_ = c.sendJSON(map[string]any{
			"type":       "pong",
			"session_id": c.currentSessionID(),
		})
	case "goodbye":
		sid := c.currentSessionID()
		c.closeSession()
		_ = c.sendJSON(map[string]any{
			"type":       "goodbye",
			"session_id": sid,
		})
		c.sendCloseAndWait(websocket.CloseNormalClosure, "goodbye")
		return false
	case "mcp":
		if c.mcpPeer != nil {
			c.mcpPeer.HandleInbound(msg.Payload)
		}
	case "presence", "screen_state":
		// Accepted as no-op in P2.
	}
	return true
}

func (c *wsClient) handleHello(msg wsInbound) {
	sid := strings.TrimSpace(msg.SessionID)
	if sid == "" {
		sid = uuid.NewString()
	}
	agentID := firstNonEmpty(msg.AgentID, msg.AgentIDAlt, c.queryAgentID, localAgentID)
	deviceID := firstNonEmpty(msg.DeviceID, c.queryDeviceID, localDeviceMAC)
	listenMode := firstNonEmpty(msg.ListenMode, "manual")

	c.sessMu.Lock()
	c.sessionID = sid
	c.agentID = agentID
	c.deviceID = deviceID
	c.listen = listenMode
	c.sessMu.Unlock()
	c.audioMu.Lock()
	c.textCursor = msg.TextCursor
	c.audioMu.Unlock()

	if err := c.startFreshSession(); err != nil {
		// Tell the page whether this is an auth problem (the key was refused
		// upstream) so it shows the actionable message right away instead of
		// reconnecting into another 401.
		code := "session_start_failed"
		if isAuthStatusError(err) {
			code = "session_auth_failed"
		}
		c.markSessionEnded(code)
		_ = c.sendJSON(map[string]any{
			"type":       "error",
			"code":       code,
			"message":    err.Error(),
			"session_id": sid,
		})
		c.sendCloseAndWait(4500, err.Error())
		return
	}

	_ = c.sendJSON(map[string]any{
		"type":             "hello",
		"memoryConnection": c.memoryConnection,
		"text_cursor":      msg.TextCursor,
		"session_id":       sid,
		"agentId":          agentID,
		"agent_id":         agentID,
		"version":          1,
		"transport":        "websocket",
		"audio_params": wsAudioParams{
			Format:        "opus",
			SampleRate:    opusSampleRate,
			Channels:      1,
			FrameDuration: opusFrameMS,
		},
	})

	// WebSocketManager attaches mcpEndpoint synchronously upon receiving our
	// hello frame. Start the WebView MCP handshake immediately after so the
	// local session receives all frontend MCP tools via notifications/tools/updated.
	if msg.Features.MCP && c.mcpPeer != nil {
		c.mcpPeer.setEnabled(true)
		go c.initWebViewMCP()
	}
}

func (c *wsClient) initWebViewMCP() {
	if c.mcpPeer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
	defer cancel()
	if err := c.mcpPeer.Initialize(ctx); err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return
		}
		// Retry once briefly in case the client attached its MCP endpoint async.
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
		if err := c.mcpPeer.Initialize(ctx); err != nil {
			c.logReason("mcp_init_failed")
			return
		}
	}
	c.mcpPeer.notifyToolsChanged()
}

func (c *wsClient) handleListen(msg wsInbound) {
	switch msg.State {
	case "start":
		// If the upstream session ended (e.g. idle timeout), revive it on listen:start.
		sess := c.currentSession()
		if sess == nil || c.inScreenLook() || isClosed(sess.Done()) {
			if err := c.startFreshSession(); err != nil {
				_ = c.sendJSON(map[string]any{
					"type":       "error",
					"code":       "session_start_failed",
					"message":    err.Error(),
					"session_id": c.currentSessionID(),
				})
			}
		}
	case "stop":
		// Qwen Omni uses server_vad; for non-realtime providers with Whisper
		// STT configured, commit the buffered audio segment.
		if sess := c.currentSession(); sess != nil {
			if committer, ok := sess.(audioCommitSession); ok {
				go func() {
					_ = committer.CommitAudio(c.ctx)
				}()
			}
		}
	}
}

func (c *wsClient) handleClientText(msg wsInbound) {
	if msg.Stage == "draft" || msg.Stage == "cancel" {
		return
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}
	sess := c.currentSession()
	if sess == nil || c.inScreenLook() || isClosed(sess.Done()) {
		if err := c.startFreshSession(); err != nil {
			_ = c.sendJSON(map[string]any{
				"type":       "error",
				"code":       "session_start_failed",
				"message":    err.Error(),
				"session_id": c.currentSessionID(),
			})
			return
		}
		sess = c.currentSession()
	}
	if sess == nil {
		return
	}
	if err := sess.SendText(c.ctx, text, msg.SuppressTTS); err != nil {
		_ = c.sendJSON(map[string]any{
			"type":       "error",
			"message":    err.Error(),
			"session_id": c.currentSessionID(),
		})
	}
}

func (c *wsClient) handleClientImage(msg wsInbound) {
	dataURL := strings.TrimSpace(msg.ImageURL)
	if data := strings.TrimSpace(msg.ImageData); data != "" {
		if strings.HasPrefix(strings.ToLower(data), "data:") {
			dataURL = data
		} else {
			format := strings.TrimSpace(strings.ToLower(msg.ImageFormat))
			if format == "" || format == "jpg" {
				format = "jpeg"
			}
			dataURL = "data:image/" + format + ";base64," + data
		}
	}
	if dataURL == "" {
		_ = c.sendJSON(map[string]any{
			"type":       "error",
			"message":    "没有接收到图像数据",
			"session_id": c.currentSessionID(),
		})
		return
	}
	sess := c.currentSession()
	if msg.ScreenLook || sess == nil || c.inScreenLook() || isClosed(sess.Done()) {
		if err := c.startSession(msg.ScreenLook); err != nil {
			_ = c.sendJSON(map[string]any{
				"type":       "error",
				"code":       "session_start_failed",
				"message":    err.Error(),
				"session_id": c.currentSessionID(),
			})
			return
		}
		sess = c.currentSession()
	}
	if sess == nil {
		return
	}
	prompt := strings.TrimSpace(msg.Text)
	if sender, ok := sess.(imageSenderSession); ok {
		if err := sender.SendImage(c.ctx, dataURL, prompt, msg.SuppressTTS); err != nil {
			_ = c.sendJSON(map[string]any{
				"type":       "error",
				"message":    err.Error(),
				"session_id": c.currentSessionID(),
			})
		}
		return
	}
	if raw, err := decodeBase64Image(dataURL); err == nil && len(raw) > 0 {
		_ = sess.AppendImage(raw)
	}
	if prompt == "" {
		prompt = "请描述这张图片"
	}
	_ = sess.SendText(c.ctx, prompt, msg.SuppressTTS)
}

func (c *wsClient) handleAbort() {
	c.audioMu.Lock()
	c.playback.Add(1)
	c.interrupted = true
	c.discardAudio = true
	c.downlink.Reset()
	c.ttsActive = false
	c.sawTextOnly = false
	// Emit first: the frontend sets `aborted` before sending abort and only
	// clears it on tts:stop, so this releases its 2.5s guard immediately and
	// independent of whether Interrupt fires an Interrupted event. The
	// Interrupted/TTSStop events that follow are coalesced by the same epoch.
	// A stop already emitted for this epoch (e.g. a previous abort whose
	// Interrupted/TTSStop were coalesced) shouldn't suppress a new abort:
	// abort is a fresh user action, so force a new epoch.
	if c.stopEmittedEpoch != 0 && c.stopEmittedEpoch == c.ttsEpoch {
		c.ttsEpoch++
		// The peer may have seen the previous stop before writeLoop
		// reacquires audioMu. Its completion belongs to the old epoch.
		c.ttsStopOutstanding = 0
		c.stopEmittedEpoch = 0
	}
	_ = c.emitTTSStopOnceLocked()
	c.audioMu.Unlock()

	if c.inScreenLook() {
		c.closeSession()
	} else if sess := c.currentSession(); sess != nil {
		_ = sess.Interrupt()
	}
}

func (c *wsClient) handleVideoFrame(encoded string) {
	if c.inScreenLook() {
		return
	}
	sess := c.currentSession()
	if sess == nil {
		return
	}
	jpeg, err := decodeBase64Image(encoded)
	if err != nil || len(jpeg) == 0 {
		return
	}
	_ = sess.AppendImage(jpeg)
}

func (c *wsClient) startFreshSession() error {
	return c.startSession(false)
}

// A screenshot must neither enter the normal conversation nor be sent again
// with the next image. Rotate the ephemeral session even for consecutive taps.
func (c *wsClient) startSession(screenLook bool) error {
	c.closeSession()

	c.sessMu.Lock()
	req := SessionRequest{
		ScreenLook: screenLook,
		DeviceID:   c.deviceID,
		ClientID:   c.queryClientID,
		AgentID:    c.agentID,
		SessionID:  c.sessionID,
		ListenMode: c.listen,
		MCP:        c.mcpClient,
	}
	c.sessMu.Unlock()
	if screenLook {
		req.MCP = nil
	}

	c.audioMu.Lock()
	epoch := c.sessionEpoch
	c.audioMu.Unlock()
	local := transport.LocalTransport{OnEvent: func(e transport.Event) error {
		return c.emitSessionEvent(epoch, e)
	}}
	sess, err := c.handler.starter(c.ctx, req, local)
	if err != nil {
		return err
	}

	c.sessMu.Lock()
	if c.ctx.Err() != nil {
		c.sessMu.Unlock()
		_ = sess.Close()
		return c.ctx.Err()
	}
	c.sess = sess
	c.screenLook = screenLook
	c.sessMu.Unlock()

	go c.watchSession(sess, epoch)
	return nil
}

func (c *wsClient) watchSession(sess Session, epoch uint64) {
	done := sess.Done()
	if done == nil {
		return
	}
	select {
	case <-c.ctx.Done():
		return
	case <-done:
	}
	c.audioMu.Lock()
	defer c.audioMu.Unlock()
	if c.sessionEpoch != epoch {
		return
	}
	c.sessMu.Lock()
	stillCurrent := c.sess == sess
	if stillCurrent {
		c.sessionEpoch++
		c.sess = nil
	}
	sid := c.sessionID
	c.sessMu.Unlock()
	if !stillCurrent || c.ctx.Err() != nil {
		return
	}
	c.markSessionEnded("ended")
	msg := "realtime session ended"
	if err := sess.Err(); err != nil && !errors.Is(err, context.Canceled) {
		msg = err.Error()
	}
	_ = c.sendJSON(map[string]any{
		"type":       "error",
		"code":       "session_ended",
		"action":     "restart_listen",
		"message":    msg,
		"session_id": sid,
	})
}

func (c *wsClient) currentSession() Session {
	c.sessMu.Lock()
	defer c.sessMu.Unlock()
	return c.sess
}

func (c *wsClient) inScreenLook() bool {
	c.sessMu.Lock()
	defer c.sessMu.Unlock()
	return c.sess != nil && c.screenLook
}

func (c *wsClient) currentSessionID() string {
	c.sessMu.Lock()
	defer c.sessMu.Unlock()
	return c.sessionID
}

func (c *wsClient) closeSession() {
	// Drop pending audio and outstanding stop bookkeeping; the connection is
	// done. c.cancel() has already been called by shutdown().
	c.audioMu.Lock()
	c.sessionEpoch++
	c.playback.Add(1)
	c.interrupted = false
	c.discardAudio = false
	c.downlink.Reset()
	c.ttsActive = false
	c.sawTextOnly = false
	c.ttsEpoch++
	c.ttsStopOutstanding = 0
	c.stopEmittedEpoch = 0
	c.audioMu.Unlock()

	c.sessMu.Lock()
	sess := c.sess
	c.sess = nil
	c.sessMu.Unlock()
	if sess != nil {
		c.markSessionEnded("closed")
		_ = sess.Close()
	}
}

// isAuthStatusError reports whether an upstream handshake error mentions an
// HTTP 401/403 refusal (the upstream key or cloud token was rejected).
func isAuthStatusError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "HTTP 401") || strings.Contains(msg, "HTTP 403")
}

// hangupError is returned to session callbacks once the client is going away;
// the error is discarded because the session is being closed anyway, and it
// tells the session's loops to stop emitting.
var hangupError = context.Canceled

func (c *wsClient) onSessionEvent(e transport.Event) error {
	c.audioMu.Lock()
	defer c.audioMu.Unlock()
	return c.sessionEventLocked(c.sessionEpoch, e)
}

// Count only transcript-bearing messages. Resumption continues from the
// client's last applied cursor without retaining a second copy of the text.
func (c *wsClient) sendTranscriptLocked(msg map[string]any) error {
	msg["text_cursor"] = c.textCursor + 1
	if err := c.sendJSON(msg); err != nil {
		return err
	}
	c.textCursor++
	return nil
}

func (c *wsClient) sessionEventLocked(epoch uint64, e transport.Event) error {
	if c.ctx.Err() != nil || epoch != c.sessionEpoch {
		return hangupError
	}
	sid := c.currentSessionID()
	if c.discardAudio && e.Kind == transport.Audio {
		return nil
	}

	switch e.Kind {
	case transport.UserTranscript:
		return c.sendTranscriptLocked(map[string]any{
			"type":       "stt",
			"text":       e.Text,
			"session_id": sid,
		})

	case transport.Emotion:
		emotion := strings.TrimSpace(e.Text)
		if emotion == "" {
			emotion = "neutral"
		}
		c.lastEmotion = emotion
		return c.sendJSON(map[string]any{
			"type":       "llm",
			"emotion":    emotion,
			"session_id": sid,
		})

	case transport.AssistantTranscript:
		emotion := c.lastEmotion
		if emotion == "" {
			emotion = "neutral"
		}
		return c.sendTranscriptLocked(map[string]any{
			"type":       "llm",
			"emotion":    emotion,
			"text":       e.Text,
			"session_id": sid,
		})

	case transport.TTSStart:
		c.interrupted = false
		c.discardAudio = false
		// A new utterance supersedes any pending stop: bump the epoch so a
		// late write completion of the old stop is ignored and the next abort
		// can emit again.
		c.ttsEpoch++
		c.ttsStopOutstanding = 0
		c.stopEmittedEpoch = 0
		c.ttsActive = true
		c.sawTextOnly = false
		c.downlink.Reset()
		return c.sendJSON(map[string]any{
			"type":       "tts",
			"state":      "start",
			"session_id": sid,
		})

	case transport.SentenceStart:
		// A text-only response has no TTSStart. Give the first sentence
		// its own stop even if the previous response was interrupted.
		if !c.ttsActive && !c.sawTextOnly {
			c.interrupted = false
			c.ttsEpoch++
			c.ttsStopOutstanding = 0
			c.stopEmittedEpoch = 0
			c.sawTextOnly = true
		}
		return c.sendTranscriptLocked(map[string]any{
			"type":       "tts",
			"state":      "sentence_start",
			"text":       e.Text,
			"session_id": sid,
		})

	case transport.SentenceEnd:
		return c.sendJSON(map[string]any{
			"type":       "tts",
			"state":      "sentence_end",
			"session_id": sid,
		})

	case transport.Audio:
		return c.downlink.WritePCM(e.PCM, e.SampleRate, c.sendBinary)

	case transport.TTSStop:
		if err := c.downlink.Flush(c.sendBinary); err != nil {
			return err
		}
		c.ttsActive = false
		c.sawTextOnly = false
		// Only emit when TTS was actually active; if an abort/Interrupted
		// already stopped this epoch emitTTSStopOnceLocked is a no-op, so the
		// frontend never sees a duplicate tts:stop for the same utterance.
		return c.emitTTSStopOnceLocked()

	case transport.ResponseDone:
		if !c.ttsActive && c.sawTextOnly {
			c.sawTextOnly = false
			return c.emitTTSStopOnceLocked()
		}
		return nil

	case transport.Interrupted:
		c.interrupted = true
		c.discardAudio = true
		c.playback.Add(1)
		// abort (local), barge-in (server VAD) and failed responses all land
		// here. Reset drops stale audio and guarantees the frontend gets a
		// tts:stop even when no TTSStop event follows (e.g. interrupted before
		// playback started, or after handleAbort already emitted one, which
		// emitTTSStopOnceLocked coalesces into a single frame).
		c.downlink.Reset()
		c.ttsActive = false
		c.sawTextOnly = false
		return c.emitTTSStopOnceLocked()

	case transport.ServerError:
		msg := strings.TrimSpace(e.Text)
		if msg == "" && e.Err != nil {
			msg = e.Err.Error()
		}
		return c.sendJSON(map[string]any{
			"type":       "error",
			"message":    msg,
			"text":       msg,
			"session_id": sid,
		})
	}
	return nil
}

// emitEvent delivers one session event to the socket. Mirrors onSessionEvent,
// but never fails the session: frames dropped because the write queue is full
// return nil (see enqueue), and events that arrive after the client hung up
// return hangupError. Use it as transport.LocalTransport.OnEvent.
func (c *wsClient) emitEvent(e transport.Event) error {
	c.audioMu.Lock()
	epoch := c.sessionEpoch
	c.audioMu.Unlock()
	return c.emitSessionEvent(epoch, e)
}

func (c *wsClient) emitSessionEvent(epoch uint64, e transport.Event) error {
	c.audioMu.Lock()
	err := c.sessionEventLocked(epoch, e)
	c.audioMu.Unlock()
	if err != nil {
		if c.ctx.Err() != nil {
			return hangupError
		}
		if errors.Is(err, errWSWriteQueueFull) {
			return nil
		}
		return err
	}
	return nil
}

func decodeBase64Image(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty image")
	}
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if idx := strings.IndexByte(s, ','); idx >= 0 {
			s = strings.TrimSpace(s[idx+1:])
		}
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func isClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s)[:maxBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}
