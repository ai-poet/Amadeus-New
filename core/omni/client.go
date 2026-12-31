// Package omni implements the WebSocket client and wire events for OpenAI and
// Qwen-Omni realtime multimodal sessions.
package omni

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

const (
	upstreamHandshakeTimeout = 3 * time.Second
	upstreamWriteTimeout     = 3 * time.Second
	defaultPingPeriod        = time.Second
	defaultPongWait          = 3 * time.Second
	maxEventSize             = 4 << 20
)

var ErrClientClosed = errors.New("omni: 上游连接已关闭")

// DialRetryPolicy 只控制 Dial 建连阶段的重试，不影响已建立的会话。
type DialRetryPolicy struct {
	MaxAttempts int             // <= 0 时共尝试 3 次，含首次拨号。
	Backoff     []time.Duration // 默认 200ms、500ms、1s，超出后复用最后一档。
	Jitter      time.Duration   // 正值时额外随机等待 [0, Jitter)。
	// Sleep 默认用可取消的定时器等待，返回错误时立即停止重试。
	Sleep func(ctx context.Context, d time.Duration) error
	// DialOnce 默认调用 dialer.DialContext。
	DialOnce func(ctx context.Context, dialer *websocket.Dialer, targetURL string, header http.Header) (*websocket.Conn, *http.Response, error)
}

type ClientConfig struct {
	URL              string
	Model            string
	Dialect          Dialect
	APIKey           string
	Header           http.Header
	Dialer           *websocket.Dialer
	Retry            *DialRetryPolicy
	HandshakeTimeout time.Duration
	PingPeriod       time.Duration
	PongWait         time.Duration
}

// Client 是一个无重连语义的 Realtime WebSocket 客户端（兼容 OpenAI 与 Qwen-Omni-Realtime）。
type Client struct {
	conn       *websocket.Conn
	dialect    Dialect
	pingPeriod time.Duration
	pongWait   time.Duration

	writeMu   sync.Mutex
	closeOnce sync.Once
	done      chan struct{}
	events    chan any
	errs      chan error
}

func Dial(ctx context.Context, config ClientConfig) (*Client, error) {
	dialer := websocket.DefaultDialer
	if config.Dialer != nil {
		dialer = config.Dialer
	}
	dialerCopy := *dialer
	dialerCopy.HandshakeTimeout = config.HandshakeTimeout
	if dialerCopy.HandshakeTimeout <= 0 {
		dialerCopy.HandshakeTimeout = upstreamHandshakeTimeout
	}
	if dialerCopy.NetDialContext == nil && dialerCopy.NetDial == nil {
		dialerCopy.NetDialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}

	targetURL := ResolveUpstreamURL(config.URL, config.Model)
	dialect := DetectDialect(targetURL, config.Model, string(config.Dialect))

	header := make(http.Header)
	for key, values := range config.Header {
		header[key] = append([]string(nil), values...)
	}
	if config.APIKey != "" {
		header.Set("Authorization", "Bearer "+config.APIKey)
	}
	if dialect == DialectOpenAI {
		header.Set("OpenAI-Beta", "realtime=v1")
	}

	conn, err := dialWithRetry(ctx, &dialerCopy, targetURL, header, config.Retry)
	if err != nil {
		return nil, err
	}

	pingPeriod := config.PingPeriod
	if pingPeriod <= 0 {
		pingPeriod = defaultPingPeriod
	}
	pongWait := config.PongWait
	if pongWait <= 0 {
		pongWait = defaultPongWait
	}
	client := &Client{
		conn:       conn,
		dialect:    dialect,
		pingPeriod: pingPeriod,
		pongWait:   pongWait,
		done:       make(chan struct{}),
		events:     make(chan any, 64),
		errs:       make(chan error, 1),
	}
	conn.SetReadLimit(maxEventSize)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	go client.readLoop()
	go client.pingLoop()
	return client, nil
}

func dialWithRetry(ctx context.Context, dialer *websocket.Dialer, targetURL string, header http.Header, retry *DialRetryPolicy) (*websocket.Conn, error) {
	var policy DialRetryPolicy
	if retry != nil {
		policy = *retry
	}
	if policy.MaxAttempts <= 0 {
		policy.MaxAttempts = 3
	}
	if len(policy.Backoff) == 0 {
		policy.Backoff = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second}
	}
	if policy.Sleep == nil {
		policy.Sleep = sleepDialBackoff
	}
	if policy.DialOnce == nil {
		policy.DialOnce = func(ctx context.Context, d *websocket.Dialer, target string, h http.Header) (*websocket.Conn, *http.Response, error) {
			return d.DialContext(ctx, target, h)
		}
	}

	for attempt := 1; ; attempt++ {
		conn, resp, err := policy.DialOnce(ctx, dialer, targetURL, header)
		if err == nil {
			if attempt > 1 {
				log.Infof("omni 上游建连成功 attempt=%d", attempt)
			}
			return conn, nil
		}
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		if attempt >= policy.MaxAttempts || !retryableDialError(ctx, err, resp) {
			if resp != nil {
				return nil, fmt.Errorf("omni: 上游握手失败（HTTP %d）: %w", resp.StatusCode, err)
			}
			return nil, fmt.Errorf("omni: 连接上游: %w", err)
		}

		d := policy.Backoff[min(attempt, len(policy.Backoff))-1]
		if policy.Jitter > 0 {
			d += rand.N(policy.Jitter)
		}
		log.Infof("omni 上游建连重试 attempt=%d/%d after=%s err=%v", attempt+1, policy.MaxAttempts, d.String(), err)
		if err := policy.Sleep(ctx, d); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}

func sleepDialBackoff(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryableDialError(ctx context.Context, err error, resp *http.Response) bool {
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return false
	}
	if resp != nil {
		code := resp.StatusCode
		return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || (code >= 500 && code < 600)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ETIMEDOUT) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	return retryableDialMessage(err.Error())
}

// retryableDialMessage 判断拨号错误文案是否属于可重试的瞬时错误。
// 除 Unix 的 errno 外，Windows 套接字经 net.OpError/syscall.Errno 输出的是
// 本地化前的系统消息："wsarecv: ..." / "connectex: No connection could be
// made because the target machine actively refused it."（WSAECONNREFUSED）、
// "forcibly closed by the remote host"（WSAECONNRESET）、"connection attempt
// failed"（WSAETIMEDOUT）等，Linux 上 errors.Is(err, syscall.ECONNREFUSED)
// 的分支永远命中不了，需要按文案兜底；在 Windows 构建里这些 errno 与
// WSAECONNREFUSED/WSAECONNRESET/WSAETIMEDOUT 是同一组常量，errors.Is 分支同样生效。
func retryableDialMessage(raw string) bool {
	msg := strings.ToLower(raw)
	for _, hint := range []string{
		"lookup", "no such host",
		"timeout",
		"connection refused",
		"actively refused it",
		"connection reset",
		"forcibly closed",
		"network is unreachable",
		"wsarecv", "wsaconnect", "wsaetimedout", "wsaeconnrefused", "wsaeconnreset",
	} {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

func (c *Client) Dialect() Dialect      { return c.dialect }
func (c *Client) Events() <-chan any    { return c.events }
func (c *Client) Errors() <-chan error  { return c.errs }
func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.done)
		err = c.conn.Close()
	})
	return err
}

func (c *Client) readLoop() {
	defer close(c.events)
	defer c.Close()
	for {
		messageType, data, err := c.conn.ReadMessage()
		if err != nil {
			select {
			case <-c.done:
				return
			default:
			}
			c.reportError(fmt.Errorf("omni: 读取上游事件: %w", err))
			return
		}
		if messageType != websocket.TextMessage {
			c.reportError(fmt.Errorf("omni: 上游发送了非文本事件（WS 类型 %d）", messageType))
			return
		}
		// 收到任意有效文本事件即续期 ReadDeadline，防止云端省略 WS Pong 时误断健康连接。
		_ = c.conn.SetReadDeadline(time.Now().Add(c.pongWait))
		event, err := DecodeServerEvent(data)
		if err != nil {
			c.reportError(err)
			return
		}
		select {
		case c.events <- event:
		case <-c.done:
			return
		}
	}
}

func (c *Client) pingLoop() {
	ticker := time.NewTicker(c.pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			deadline := time.Now().Add(upstreamWriteTimeout)
			if err := c.conn.WriteControl(websocket.PingMessage, nil, deadline); err != nil {
				c.reportError(fmt.Errorf("omni: 上游 ping 失败: %w", err))
				_ = c.Close()
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *Client) reportError(err error) {
	select {
	case c.errs <- err:
	default:
	}
}

func (c *Client) send(event any) error {
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("omni: 编码客户端事件: %w", err)
	}
	select {
	case <-c.done:
		return ErrClientClosed
	default:
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.done:
		return ErrClientClosed
	default:
	}
	if err := c.conn.SetWriteDeadline(time.Now().Add(upstreamWriteTimeout)); err != nil {
		return err
	}
	if err := c.conn.WriteMessage(websocket.TextMessage, data); err != nil {
		return fmt.Errorf("omni: 写入上游事件: %w", err)
	}
	return nil
}

func (c *Client) UpdateSession(session SessionConfig) error {
	return c.send(SessionUpdateEvent{Type: EventSessionUpdate, Session: session})
}

// ClearTools sends a partial session.update whose session object is exactly
// {"tools":[]}. UpdateSession cannot express this: SessionConfig.Tools is
// `json:"tools,omitempty"`, so an empty slice omits the field and the server
// would keep the previously published tools. The frame goes through send, so
// it shares the writeMu serialisation and write deadline with every other
// frame on this connection (single writer guarantee).
func (c *Client) ClearTools() error {
	return c.send(map[string]any{
		"type":    EventSessionUpdate,
		"session": map[string]any{"tools": []Tool{}},
	})
}

// UpdateInstructions 只更新会话 instructions，其余会话配置保持不变（千问实时接口支持部分更新）。
func (c *Client) UpdateInstructions(instructions string) error {
	return c.send(map[string]any{
		"type": EventSessionUpdate,
		"session": map[string]any{
			"instructions": instructions,
		},
	})
}

// UpdateTurnDetection sends explicit nulls to disable VAD for push-to-talk.
func (c *Client) UpdateTurnDetection(detection *TurnDetection) error {
	if c.dialect == DialectQwen {
		return c.send(map[string]any{
			"type": EventSessionUpdate,
			"session": map[string]any{
				"turn_detection": detection,
			},
		})
	}
	return c.send(map[string]any{"type": EventSessionUpdate, "session": map[string]any{
		"turn_detection": detection, "audio": map[string]any{"input": map[string]any{"turn_detection": detection}},
	}})
}

// AppendAudio 发送 PCM16 16k 单声道小端字节流。
func (c *Client) AppendAudio(pcm []byte) error {
	return c.send(InputAudioBufferAppendEvent{
		Type:  EventInputAudioBufferAppend,
		Audio: base64.StdEncoding.EncodeToString(pcm),
	})
}

// AppendImage 发送 JPG/JPEG 图像字节流（Qwen-Omni-Realtime input_image_buffer.append）。
func (c *Client) AppendImage(jpeg []byte) error {
	return c.send(InputImageBufferAppendEvent{
		Type:  EventInputImageBufferAppend,
		Image: base64.StdEncoding.EncodeToString(jpeg),
	})
}

func (c *Client) CommitInputAudio() error {
	return c.send(InputAudioBufferCommitEvent{Type: EventInputAudioBufferCommit})
}

func (c *Client) ClearInputAudio() error {
	return c.send(InputAudioBufferClearEvent{Type: EventInputAudioBufferClear})
}

func (c *Client) CreateResponse() error {
	return c.CreateResponseWithID("")
}

func (c *Client) CreateResponseWithID(id string) error {
	return c.send(ResponseCreateEvent{Type: EventResponseCreate, EventID: id})
}

// CreateResponseWithInstructions 在本次 response.create 上携带响应级 instructions（不改变会话配置）。
func (c *Client) CreateResponseWithInstructions(id, instructions string) error {
	return c.send(ResponseCreateEvent{
		Type: EventResponseCreate, EventID: id,
		Response: &ResponseRequest{Instructions: instructions},
	})
}

// CreateTextResponseWithID 只覆盖本次输出模态，不改变后续语音轮的会话配置。
func (c *Client) CreateTextResponseWithID(id string) error {
	return c.send(ResponseCreateEvent{
		Type: EventResponseCreate, EventID: id,
		Response: &ResponseRequest{Modalities: []string{"text"}},
	})
}

func (c *Client) CreateFunctionCallOutput(callID, output string) error {
	return c.send(ConversationItemCreateEvent{
		Type: EventConversationItemCreate,
		Item: ConversationItem{
			Type:   "function_call_output",
			CallID: callID,
			Output: output,
		},
	})
}

func (c *Client) CreateUserMessage(content []ConversationContent) error {
	return c.CreateMessage("user", content)
}

func (c *Client) CreateMessage(role string, content []ConversationContent) error {
	return c.send(ConversationItemCreateEvent{
		Type: EventConversationItemCreate,
		Item: ConversationItem{
			Type:    "message",
			Role:    role,
			Content: content,
		},
	})
}

func (c *Client) DeleteConversationItem(itemID string) error {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return errors.New("omni: 删除对话项缺少 item_id")
	}
	return c.send(ConversationItemDeleteEvent{
		Type:   EventConversationItemDelete,
		ItemID: itemID,
	})
}

func (c *Client) CancelResponse(responseID string) error {
	return c.send(ResponseCancelEvent{Type: EventResponseCancel, ResponseID: responseID})
}
