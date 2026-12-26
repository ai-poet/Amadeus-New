package wsclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/internal/cloudapi"
)

const (
	maxQueueSize           = 200
	queueTTL               = 60 * time.Second
	heartbeatInterval      = 25 * time.Second
	backoffBase            = 800 * time.Millisecond
	backoffMax             = 20 * time.Second
	shutdownBackoffBase    = 3 * time.Second
	maxConsecutiveShutdown = 3
	stableConnectionWindow = 30 * time.Second
	maxRetryAttempts       = 8
)

// ConnectOptions configures a WebSocket session against cyber-spirit-server /xiaozhi/v1.
type ConnectOptions struct {
	DeviceID     string
	ClientID     string
	AgentID      string
	SessionID    string
	Token        string
	ListenMode   ListenMode
	URL          string
	UplinkFormat string // "opus" (default) or "pcm" (cyber-spirit-server native 16k PCM16 fallback)
	Location     *ClientLocation
	UserPersona  *string
}

// ReadyInfo is delivered once handshake completes.
type ReadyInfo struct {
	SessionID   string
	AgentID     string
	AudioParams AudioParams
}

// Callbacks receives lifecycle, message, binary audio, MCP, and error notifications.
type Callbacks struct {
	OnState   func(ConnectionState)
	OnReady   func(ReadyInfo)
	OnMessage func(ServerMessage)
	OnAudio   func(frame []byte)
	OnMCP     func(payload JSONRPCMessage)
	OnError   func(message string, fatal bool)
}

type queuedMessage struct {
	raw     []byte
	at      time.Time
	expires time.Time // zero means at.Add(queueTTL)
}

func itemExpired(item queuedMessage, now time.Time) bool {
	if item.at.Before(now.Add(-queueTTL)) {
		return true
	}
	if !item.expires.IsZero() && !now.Before(item.expires) {
		return true
	}
	return false
}

// Manager is the Go implementation of amadeus-system's WebSocketManager.ts,
// strictly aligned with cyber-spirit-server's /xiaozhi/v1 protocol.
type Manager struct {
	mu sync.Mutex

	dialer        *websocket.Dialer
	cb            Callbacks
	opts          *ConnectOptions
	conn          *websocket.Conn
	connSeq       uint64
	writeMu       sync.Mutex
	state         ConnectionState
	queue         []queuedMessage
	attempt       int
	shutdownCount int
	manualClose   bool
	selfClosed    bool
	lastAliveAt   time.Time

	sessionID   string
	audioParams AudioParams
	listenMode  ListenMode
	helloAt     time.Time
	hasHello    bool

	stopHB    chan struct{}
	retryTmr  *time.Timer
	nowFn     func() time.Time
}

func NewManager(cb Callbacks) *Manager {
	return &Manager{
		dialer: &websocket.Dialer{
			HandshakeTimeout: 15 * time.Second,
		},
		cb:          cb,
		state:       StateIdle,
		audioParams: DefaultAudioParams,
		listenMode:  ListenManual,
		nowFn:       time.Now,
	}
}

func (m *Manager) State() ConnectionState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *Manager) SessionID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionID
}

func (m *Manager) AudioParams() AudioParams {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.audioParams
}

func (m *Manager) ListenMode() ListenMode {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listenMode
}

func (m *Manager) SetListenMode(mode ListenMode) {
	m.mu.Lock()
	m.listenMode = mode
	if m.opts != nil {
		m.opts.ListenMode = mode
	}
	m.mu.Unlock()
}

func (m *Manager) UpdateToken(token string) {
	m.mu.Lock()
	if m.opts != nil {
		m.opts.Token = token
	}
	m.mu.Unlock()
}

func (m *Manager) UpdateLocation(loc *ClientLocation) {
	if loc == nil {
		return
	}
	cp := *loc
	m.mu.Lock()
	if m.opts != nil {
		m.opts.Location = &cp
	}
	m.mu.Unlock()
}

// BuildURLAndHeaders constructs the dial URL and HTTP headers matching cyber-spirit-server's
// extractDeviceClientAndAgentID & checkChatDeviceOwner (both header + query compatibility).
func BuildURLAndHeaders(o ConnectOptions) (string, http.Header, error) {
	base := strings.TrimSpace(o.URL)
	if base == "" {
		base = cloudapi.DefaultRealtimeWSURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	}
	q := u.Query()
	q.Set("device-id", o.DeviceID)
	q.Set("client-id", o.ClientID)
	if o.AgentID != "" {
		q.Set("agent-id", o.AgentID)
	}
	tok := cloudapi.NormalizeToken(o.Token)
	if tok != "" {
		q.Set("token", tok)
	}
	q.Set("protocol-version", "1")
	u.RawQuery = q.Encode()

	hdr := http.Header{}
	hdr.Set("Protocol-Version", "1")
	if o.DeviceID != "" {
		hdr.Set("Device-Id", o.DeviceID)
	}
	if o.ClientID != "" {
		hdr.Set("Client-Id", o.ClientID)
	}
	if o.AgentID != "" {
		hdr.Set("Agent-Id", o.AgentID)
	}
	if tok != "" {
		hdr.Set("Authorization", "Bearer "+tok)
	}
	return u.String(), hdr, nil
}

// Connect opens (or deduplicates) a real-time WebSocket session.
func (m *Manager) Connect(opts ConnectOptions) {
	m.mu.Lock()
	if opts.ListenMode != "" {
		m.listenMode = opts.ListenMode
	}
	if m.opts != nil &&
		m.opts.DeviceID == opts.DeviceID &&
		m.opts.AgentID == opts.AgentID &&
		m.opts.SessionID == opts.SessionID &&
		m.opts.Token == opts.Token &&
		m.opts.URL == opts.URL &&
		(m.state == StateConnecting || m.state == StateHandshaking || m.state == StateReconnecting || m.state == StateConnected) {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	m.Disconnect(true)

	cp := opts
	if cp.ListenMode == "" {
		cp.ListenMode = m.ListenMode()
	}
	m.mu.Lock()
	m.opts = &cp
	m.manualClose = false
	m.attempt = 0
	m.shutdownCount = 0
	m.mu.Unlock()

	m.open()
}

// ReconnectNow tears down any existing socket and reconnects immediately, preserving
// session ID and queued messages.
func (m *Manager) ReconnectNow() {
	m.mu.Lock()
	if m.opts == nil {
		m.mu.Unlock()
		return
	}
	m.stopHeartbeatLocked()
	m.stopRetryTimerLocked()
	oldConn := m.detachConnLocked()
	m.manualClose = false
	m.attempt = 0
	m.shutdownCount = 0
	m.mu.Unlock()

	closeWSQuiet(oldConn)
	m.open()
}

// Disconnect closes the active socket, cancels retries/heartbeat, and drops queued turns.
func (m *Manager) Disconnect(silent bool) {
	m.mu.Lock()
	m.manualClose = true
	m.stopRetryTimerLocked()
	m.stopHeartbeatLocked()
	oldConn := m.detachConnLocked()
	m.queue = nil
	m.mu.Unlock()

	closeWSQuiet(oldConn)
	if !silent {
		m.setState(StateClosed)
	}
}

func (m *Manager) open() {
	m.mu.Lock()
	if m.opts == nil || m.manualClose {
		m.mu.Unlock()
		return
	}
	oldConn := m.detachConnLocked()
	m.hasHello = false
	m.helloAt = time.Time{}
	m.selfClosed = false
	m.connSeq++
	seq := m.connSeq
	opts := *m.opts
	nextState := StateConnecting
	if m.attempt > 0 {
		nextState = StateReconnecting
	}
	m.mu.Unlock()

	closeWSQuiet(oldConn)
	m.setState(nextState)

	go m.dialAndRun(seq, opts)
}

func (m *Manager) dialAndRun(seq uint64, opts ConnectOptions) {
	dialURL, headers, err := BuildURLAndHeaders(opts)
	if err != nil {
		m.fail(fmt.Sprintf("无效的实时服务地址: %v", err))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	conn, resp, err := m.dialer.DialContext(ctx, dialURL, headers)
	cancel()

	if err != nil {
		m.mu.Lock()
		stale := seq != m.connSeq || m.manualClose
		m.mu.Unlock()
		if stale {
			return
		}
		// HTTP 401/403 during WS upgrade (e.g. checkChatDeviceOwner mismatch) is fatal.
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			m.fail(fmt.Sprintf("实时服务鉴权拒绝（HTTP %d）", resp.StatusCode))
			return
		}
		m.emitError("实时连接异常", false)
		m.scheduleRetry(false)
		return
	}

	m.mu.Lock()
	if seq != m.connSeq || m.manualClose {
		m.mu.Unlock()
		closeWSQuiet(conn)
		return
	}
	m.conn = conn
	m.lastAliveAt = m.nowFn()
	m.mu.Unlock()

	m.setState(StateHandshaking)
	if err := m.sendHello(conn, opts); err != nil {
		m.handleClose(seq, conn, websocket.CloseAbnormalClosure, err.Error())
		return
	}

	for {
		msgType, payload, err := conn.ReadMessage()
		if err != nil {
			code := websocket.CloseAbnormalClosure
			reason := err.Error()
			if ce, ok := err.(*websocket.CloseError); ok {
				code = ce.Code
				reason = ce.Text
			}
			m.handleClose(seq, conn, code, reason)
			return
		}

		m.mu.Lock()
		if seq != m.connSeq {
			m.mu.Unlock()
			return
		}
		m.lastAliveAt = m.nowFn()
		m.mu.Unlock()

		if msgType == websocket.BinaryMessage {
			if m.cb.OnAudio != nil {
				m.cb.OnAudio(payload)
			}
			continue
		}
		if msgType == websocket.TextMessage {
			m.handleText(seq, conn, payload)
		}
	}
}

func (m *Manager) sendHello(conn *websocket.Conn, opts ConnectOptions) error {
	mode := m.ListenMode()
	if mode == "" {
		mode = opts.ListenMode
	}
	if mode == "" {
		mode = ListenManual
	}
	ap := DefaultAudioParams
	if opts.UplinkFormat == "pcm" {
		ap.Format = "pcm"
	}
	hello := ClientHello{
		Type:        "hello",
		DeviceID:    opts.DeviceID,
		ClientType:  "app",
		Transport:   "websocket",
		Version:     1,
		SessionID:   opts.SessionID,
		AgentID:     opts.AgentID,
		AgentIDAlt:  opts.AgentID,
		ListenMode:  mode,
		Features:    map[string]bool{"mcp": true},
		AudioParams: ap,
		Location:    opts.Location,
		UserPersona: opts.UserPersona,
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		return err
	}
	return m.writeMessage(conn, websocket.TextMessage, raw)
}

func (m *Manager) handleText(seq uint64, conn *websocket.Conn, raw []byte) {
	var msg ServerMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	switch msg.Type {
	case "hello":
		m.onHello(seq, conn, msg)
	case "mcp":
		if len(msg.Payload) > 0 && m.cb.OnMCP != nil {
			var rpc JSONRPCMessage
			if err := json.Unmarshal(msg.Payload, &rpc); err == nil {
				go m.cb.OnMCP(rpc)
			}
		}
	default:
		if m.cb.OnMessage != nil {
			m.cb.OnMessage(msg)
		}
	}
}

func (m *Manager) onHello(seq uint64, conn *websocket.Conn, hello ServerMessage) {
	m.mu.Lock()
	if seq != m.connSeq {
		m.mu.Unlock()
		return
	}
	// cyber-spirit-server intentionally sends two identical hello replies on first WS handshake.
	if m.hasHello {
		m.mu.Unlock()
		return
	}
	m.hasHello = true
	m.helloAt = m.nowFn()
	m.sessionID = hello.SessionID
	if m.opts != nil && m.opts.SessionID == "" && hello.SessionID != "" {
		m.opts.SessionID = hello.SessionID
	}
	if hello.AudioParams != nil && hello.AudioParams.SampleRate > 0 {
		m.audioParams = *hello.AudioParams
	} else {
		m.audioParams = DefaultAudioParams
	}
	m.attempt = 0
	ready := ReadyInfo{
		SessionID:   m.sessionID,
		AgentID:     hello.EffectiveAgentID(),
		AudioParams: m.audioParams,
	}
	queued := m.takeFreshQueueLocked()
	m.startHeartbeatLocked(seq, conn)
	m.mu.Unlock()

	m.setState(StateConnected)
	for _, raw := range queued {
		_ = m.writeMessage(conn, websocket.TextMessage, raw)
	}
	if m.cb.OnReady != nil {
		m.cb.OnReady(ready)
	}
}

func (m *Manager) handleClose(seq uint64, conn *websocket.Conn, code int, reason string) {
	m.mu.Lock()
	if seq != m.connSeq {
		m.mu.Unlock()
		return
	}
	m.stopHeartbeatLocked()
	if m.conn == conn {
		m.conn = nil
	}
	manual := m.manualClose
	selfClosed := m.selfClosed
	m.selfClosed = false
	m.mu.Unlock()

	closeWSQuiet(conn)

	if manual {
		m.setState(StateClosed)
		return
	}
	if selfClosed {
		m.scheduleRetry(false)
		return
	}
	lowerReason := strings.ToLower(strings.TrimSpace(reason))
	if code == 4409 || strings.Contains(lowerReason, "replaced") {
		m.fail("当前账号已在其他页面或设备上打开，本页连接已断开。请关闭其他页面后重试。")
		return
	}
	if code >= 4000 && code < 5000 {
		msg := strings.TrimSpace(reason)
		if msg == "" {
			msg = fmt.Sprintf("服务端拒绝连接（%d）", code)
		}
		m.fail(msg)
		return
	}
	serverShutdown := code == websocket.CloseNormalClosure && lowerReason == "server shutdown"
	m.scheduleRetry(serverShutdown)
}

func (m *Manager) startHeartbeatLocked(seq uint64, conn *websocket.Conn) {
	m.stopHeartbeatLocked()
	stopCh := make(chan struct{})
	m.stopHB = stopCh
	m.lastAliveAt = m.nowFn()

	go func() {
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				m.mu.Lock()
				if seq != m.connSeq || m.conn != conn {
					m.mu.Unlock()
					return
				}
				silentFor := m.nowFn().Sub(m.lastAliveAt)
				if silentFor > heartbeatInterval*2 {
					m.selfClosed = true
					m.mu.Unlock()
					m.emitError("连接无响应，正在重连", false)
					_ = m.writeControlClose(conn, websocket.CloseNormalClosure, "heartbeat timeout")
					_ = conn.Close()
					return
				}
				m.mu.Unlock()
				_ = m.writeMessage(conn, websocket.TextMessage, []byte(`{"type":"ping"}`))
			}
		}
	}()
}

func (m *Manager) stopHeartbeatLocked() {
	if m.stopHB != nil {
		close(m.stopHB)
		m.stopHB = nil
	}
}

func (m *Manager) stopRetryTimerLocked() {
	if m.retryTmr != nil {
		m.retryTmr.Stop()
		m.retryTmr = nil
	}
}

func (m *Manager) detachConnLocked() *websocket.Conn {
	m.connSeq++
	c := m.conn
	m.conn = nil
	return c
}

func (m *Manager) scheduleRetry(serverShutdown bool) {
	m.mu.Lock()
	if m.manualClose || m.opts == nil {
		m.mu.Unlock()
		m.setState(StateClosed)
		return
	}
	delay := backoffBase << m.attempt
	if serverShutdown {
		stable := m.hasHello && m.nowFn().Sub(m.helloAt) >= stableConnectionWindow
		if stable {
			m.shutdownCount = 1
		} else {
			m.shutdownCount++
		}
		if m.shutdownCount >= maxConsecutiveShutdown {
			m.mu.Unlock()
			m.fail("服务端多次关闭连接，当前账号可能已在其他页面打开。请关闭其他页面或稍后重试。")
			return
		}
		sDelay := shutdownBackoffBase << (m.shutdownCount - 1)
		if sDelay > delay {
			delay = sDelay
		}
	} else {
		m.shutdownCount = 0
	}
	if m.attempt >= maxRetryAttempts {
		m.mu.Unlock()
		m.fail("多次重连失败，已暂停自动重连")
		return
	}
	m.attempt++
	if delay > backoffMax {
		delay = backoffMax
	}
	m.stopRetryTimerLocked()
	m.retryTmr = time.AfterFunc(delay, func() {
		m.open()
	})
	m.mu.Unlock()

	m.setState(StateReconnecting)
}

// Send marshals and sends a JSON client frame, queuing with 60s TTL while handshaking/reconnecting.
func (m *Manager) Send(msg any) error {
	return m.SendExpiring(msg, 0)
}

// SendExpiring marshals and sends a JSON client frame. When not yet connected, the frame is
// queued with a per-item TTL (ttl<=0 defaults to queueTTL=60s; never exceeds queueTTL).
func (m *Manager) SendExpiring(msg any, ttl time.Duration) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.state == StateConnected && m.conn != nil {
		conn := m.conn
		m.mu.Unlock()
		return m.writeMessage(conn, websocket.TextMessage, raw)
	}
	now := m.nowFn()
	fresh := m.queue[:0]
	for _, item := range m.queue {
		if !itemExpired(item, now) {
			fresh = append(fresh, item)
		}
	}
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	fresh = append(fresh, queuedMessage{raw: raw, at: now, expires: exp})
	if len(fresh) > maxQueueSize {
		fresh = fresh[len(fresh)-maxQueueSize:]
	}
	m.queue = fresh
	m.mu.Unlock()
	return nil
}

// SendImmediate writes a JSON client frame only when StateConnected && conn != nil.
// When disconnected or reconnecting, it returns nil without queueing for replay.
func (m *Manager) SendImmediate(msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.state != StateConnected || m.conn == nil {
		m.mu.Unlock()
		return nil
	}
	conn := m.conn
	m.mu.Unlock()
	return m.writeMessage(conn, websocket.TextMessage, raw)
}

// SendAudio writes one raw binary audio frame (Opus packet or PCM16 frame).
func (m *Manager) SendAudio(frame []byte) error {
	if len(frame) == 0 {
		return nil
	}
	m.mu.Lock()
	if m.state != StateConnected || m.conn == nil {
		m.mu.Unlock()
		return nil
	}
	conn := m.conn
	m.mu.Unlock()
	return m.writeMessage(conn, websocket.BinaryMessage, frame)
}

// SendMCP sends a JSON-RPC payload wrapped in type:"mcp" immediately on the active socket.
func (m *Manager) SendMCP(payload any) error {
	raw, err := json.Marshal(ClientMCP{Type: "mcp", Payload: payload})
	if err != nil {
		return err
	}
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	if conn == nil {
		return nil
	}
	return m.writeMessage(conn, websocket.TextMessage, raw)
}

func (m *Manager) takeFreshQueueLocked() [][]byte {
	now := m.nowFn()
	var out [][]byte
	for _, item := range m.queue {
		if !itemExpired(item, now) {
			out = append(out, item.raw)
		}
	}
	m.queue = nil
	return out
}

func (m *Manager) writeMessage(conn *websocket.Conn, msgType int, data []byte) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteMessage(msgType, data)
}

func (m *Manager) writeControlClose(conn *websocket.Conn, code int, text string) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	return conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, text), time.Now().Add(2*time.Second))
}

func (m *Manager) setState(s ConnectionState) {
	m.mu.Lock()
	if m.state == s {
		m.mu.Unlock()
		return
	}
	m.state = s
	cb := m.cb.OnState
	m.mu.Unlock()
	if cb != nil {
		cb(s)
	}
}

func (m *Manager) emitError(msg string, fatal bool) {
	if m.cb.OnError != nil {
		m.cb.OnError(msg, fatal)
	}
}

func (m *Manager) fail(msg string) {
	m.emitError(msg, true)
	m.setState(StateFailed)
}

func closeWSQuiet(conn *websocket.Conn) {
	if conn == nil {
		return
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "client disconnect"), time.Now().Add(500*time.Millisecond))
	_ = conn.Close()
}
