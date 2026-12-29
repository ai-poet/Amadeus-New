package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Transport abstracts the JSON-RPC byte stream between Client and Server so
// the same serialization code works in-process and over future WebSockets.
type Transport interface {
	Send(ctx context.Context, msg []byte) error
	Recv() <-chan []byte
	Close() error
}

type inProcTransport struct {
	server    *Server
	recv      chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func newInProcTransport(server *Server) *inProcTransport {
	t := &inProcTransport{
		server: server,
		recv:   make(chan []byte, 64),
		done:   make(chan struct{}),
	}
	if server != nil {
		server.OnToolsUpdated(func(msg []byte) {
			cp := append([]byte(nil), msg...)
			select {
			case <-t.done:
			case t.recv <- cp:
			default:
				// Avoid deadlocking server if nobody is draining.
			}
		})
	}
	return t
}

func (t *inProcTransport) Send(ctx context.Context, msg []byte) error {
	select {
	case <-t.done:
		return errors.New("mcp: transport closed")
	default:
	}
	if t.server == nil {
		return errors.New("mcp: server is nil")
	}
	payload := append([]byte(nil), msg...)
	go func() {
		reply, ok := t.server.HandleJSONRPC(ctx, payload)
		if !ok {
			return
		}
		select {
		case <-t.done:
		case <-ctx.Done():
		case t.recv <- reply:
		}
	}()
	return nil
}

func (t *inProcTransport) Recv() <-chan []byte {
	return t.recv
}

func (t *inProcTransport) Close() error {
	t.closeOnce.Do(func() {
		close(t.done)
	})
	return nil
}

// ClientOptions configures a local MCP Client.
type ClientOptions struct {
	Server    *Server
	Transport Transport
	Name      string
	Version   string
	Debounce  time.Duration
	OnLog     func(format string, args ...any)
}

// Client is a local MCP client communicating over a JSON-RPC Transport.
type Client struct {
	transport Transport
	name      string
	version   string
	debounce  time.Duration
	onLog     func(format string, args ...any)

	nextID atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan rawResponse

	infoMu          sync.RWMutex
	serverName      string
	serverVersion   string
	protocolVersion string
	instructions    string

	// cbMu guards the subscriber set, the debounce timer and closed. Several
	// sessions share one Client, so notifications/tools/updated fans out to
	// every subscriber instead of a single callback slot.
	cbMu          sync.Mutex
	toolsSubs     map[uint64]func()
	nextSubID     uint64
	debounceTimer *time.Timer
	closed        bool

	done      chan struct{}
	closeOnce sync.Once
}

type rawResponse struct {
	Result json.RawMessage
	Error  *RPCError
}

// NewClient constructs an in-process MCP client talking to server.
func NewClient(server *Server) *Client {
	return NewClientWithOptions(ClientOptions{Server: server})
}

// NewClientWithOptions constructs a Client with custom transport or options.
func NewClientWithOptions(opts ClientOptions) *Client {
	tr := opts.Transport
	if tr == nil {
		tr = newInProcTransport(opts.Server)
	}
	name := opts.Name
	if name == "" {
		name = "amadeus-session"
	}
	ver := opts.Version
	if ver == "" {
		ver = "1.0.0"
	}
	debounce := opts.Debounce
	if debounce <= 0 {
		debounce = 100 * time.Millisecond
	}
	c := &Client{
		transport: tr,
		name:      name,
		version:   ver,
		debounce:  debounce,
		onLog:     opts.OnLog,
		pending:   make(map[string]chan rawResponse),
		toolsSubs: make(map[uint64]func()),
		done:      make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *Client) logf(format string, args ...any) {
	if c.onLog != nil {
		c.onLog(format, args...)
	}
}

func (c *Client) readLoop() {
	recv := c.transport.Recv()
	for {
		select {
		case <-c.done:
			c.failAllPending(errors.New("mcp: client closed"))
			return
		case msg, ok := <-recv:
			if !ok {
				c.failAllPending(errors.New("mcp: transport closed"))
				return
			}
			c.handleInbound(msg)
		}
	}
}

func (c *Client) handleInbound(msg []byte) {
	var parsed struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(msg, &parsed); err != nil {
		return
	}
	// Notification from server (method present, no id).
	if parsed.Method != "" && !hasValidID(parsed.ID) {
		if parsed.Method == MethodNotificationToolsUpdated || parsed.Method == MethodNotificationToolsListChanged {
			c.scheduleToolsChanged()
		}
		return
	}
	// Reverse request (method present AND id): the built-in server never sends
	// one. Log and drop it without replying, as the MCP role contract requires.
	if parsed.Method != "" && hasValidID(parsed.ID) {
		c.logf("mcp: dropped unsolicited reverse request %q from server", parsed.Method)
		return
	}
	// Response to our pending request.
	if hasValidID(parsed.ID) {
		key := canonicalID(parsed.ID)
		c.pendingMu.Lock()
		ch, ok := c.pending[key]
		if ok {
			delete(c.pending, key)
		}
		c.pendingMu.Unlock()
		if ok {
			ch <- rawResponse{Result: parsed.Result, Error: parsed.Error}
		}
	}
}

func canonicalID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return "s:" + s
	}
	var n int64
	if json.Unmarshal(trimmed, &n) == nil {
		return "n:" + strconv.FormatInt(n, 10)
	}
	return string(trimmed)
}

func (c *Client) failAllPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for k, ch := range c.pending {
		delete(c.pending, k)
		ch <- rawResponse{Error: &RPCError{Code: -32000, Message: err.Error()}}
	}
}

func (c *Client) scheduleToolsChanged() {
	c.cbMu.Lock()
	defer c.cbMu.Unlock()
	if c.closed || len(c.toolsSubs) == 0 {
		return
	}
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
	}
	c.debounceTimer = time.AfterFunc(c.debounce, func() {
		c.cbMu.Lock()
		if c.closed {
			c.cbMu.Unlock()
			return
		}
		fns := make([]func(), 0, len(c.toolsSubs))
		for _, fn := range c.toolsSubs {
			fns = append(fns, fn)
		}
		c.cbMu.Unlock()
		for _, fn := range fns {
			fn()
		}
	})
}

func (c *Client) roundTrip(ctx context.Context, method string, params any) (rawResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return rawResponse{}, err
	}
	id := c.nextID.Add(1)
	key := "n:" + strconv.FormatInt(id, 10)
	reqBytes, err := NewJSONRPCRequest(id, method, params)
	if err != nil {
		return rawResponse{}, err
	}
	ch := make(chan rawResponse, 1)
	c.pendingMu.Lock()
	select {
	case <-c.done:
		c.pendingMu.Unlock()
		return rawResponse{}, errors.New("mcp: client closed")
	default:
	}
	c.pending[key] = ch
	c.pendingMu.Unlock()

	if err := c.transport.Send(ctx, reqBytes); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
		return rawResponse{}, err
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
		return rawResponse{}, ctx.Err()
	case <-c.done:
		return rawResponse{}, errors.New("mcp: client closed")
	}
}

// Initialize runs the MCP initialize handshake and sends notifications/initialized.
func (c *Client) Initialize(ctx context.Context) error {
	resp, err := c.roundTrip(ctx, MethodInitialize, map[string]any{
		"protocolVersion": DefaultProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    c.name,
			"version": c.version,
		},
	})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	var out struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return fmt.Errorf("mcp: decode initialize result: %w", err)
	}
	c.infoMu.Lock()
	c.serverName = out.ServerInfo.Name
	c.serverVersion = out.ServerInfo.Version
	c.protocolVersion = out.ProtocolVersion
	c.instructions = out.Instructions
	c.infoMu.Unlock()

	notif, err := NewJSONRPCNotification(MethodNotificationInitialized, nil)
	if err != nil {
		return err
	}
	return c.transport.Send(ctx, notif)
}

// ListTools fetches the visible tool list from the server.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	resp, err := c.roundTrip(ctx, MethodToolsList, map[string]any{})
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	var out struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, fmt.Errorf("mcp: decode tools/list result: %w", err)
	}
	if out.Tools == nil {
		return []Tool{}, nil
	}
	return out.Tools, nil
}

// CallTool invokes a tool by its original name (containing dots).
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (CallToolResult, error) {
	trimmed := bytes.TrimSpace(args)
	var rawArgs json.RawMessage
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		rawArgs = json.RawMessage(`{}`)
	} else {
		rawArgs = json.RawMessage(trimmed)
	}
	resp, err := c.roundTrip(ctx, MethodToolsCall, map[string]any{
		"name":      name,
		"arguments": rawArgs,
	})
	if err != nil {
		return CallToolResult{}, err
	}
	if resp.Error != nil {
		return CallToolResult{}, resp.Error
	}
	var out CallToolResult
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return CallToolResult{}, fmt.Errorf("mcp: decode tools/call result: %w", err)
	}
	return out, nil
}

// OnToolsChanged registers a debounced callback invoked when the server sends
// notifications/tools/updated, and returns a function that removes only this
// subscription. Multiple sessions may subscribe to the same Client; one
// session closing never clears another session's subscription. Passing a nil
// callback is a no-op that returns an empty unsubscribe function.
//
// Registration is committed under the same lock as Close: once Close has
// cleared the subscriber set (and set closed) a concurrent registration is
// refused (empty unsubscribe) instead of leaving a subscription on a closed
// client.
func (c *Client) OnToolsChanged(fn func()) (unsubscribe func()) {
	if fn == nil {
		return func() {}
	}
	c.cbMu.Lock()
	if c.closed {
		c.cbMu.Unlock()
		return func() {}
	}
	if c.toolsSubs == nil {
		c.toolsSubs = make(map[uint64]func())
	}
	c.nextSubID++
	id := c.nextSubID
	c.toolsSubs[id] = fn
	c.cbMu.Unlock()
	return func() {
		c.cbMu.Lock()
		delete(c.toolsSubs, id)
		if len(c.toolsSubs) == 0 && c.debounceTimer != nil {
			c.debounceTimer.Stop()
			c.debounceTimer = nil
		}
		c.cbMu.Unlock()
	}
}

// ToolsGeneration returns the in-process server's visible-tools generation, or
// 0 when the client does not talk to a *Server directly (custom transport).
func (c *Client) ToolsGeneration() uint64 {
	tr, ok := c.transport.(*inProcTransport)
	if !ok || tr == nil || tr.server == nil {
		return 0
	}
	return tr.server.ToolsGeneration()
}

// ServerInfo returns the server metadata negotiated during Initialize.
func (c *Client) ServerInfo() (name, version, protocolVersion string) {
	c.infoMu.RLock()
	defer c.infoMu.RUnlock()
	return c.serverName, c.serverVersion, c.protocolVersion
}

// Close shuts down the client and its transport. The closed flag, subscriber
// set and debounce timer are cleared under cbMu together with close(done), so
// a concurrent OnToolsChanged sees either a closed client (refused) or is
// visited by the cleared set.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.cbMu.Lock()
		c.closed = true
		if c.debounceTimer != nil {
			c.debounceTimer.Stop()
			c.debounceTimer = nil
		}
		c.toolsSubs = nil
		close(c.done)
		c.cbMu.Unlock()
		err = c.transport.Close()
	})
	return err
}
