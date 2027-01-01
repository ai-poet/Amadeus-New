package appserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ai-poet/amadeus-system-new/contracts"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/memory"
)

// wsMCPBridge bridges the WebView's MCP endpoint (over {"type":"mcp","payload":...}
// WebSocket envelopes) with the in-process Go built-in MCP client (reminders) into
// a single composite *mcp.Client passed to local BYOK sessions (DEEP-03).
//
// Tool routing:
//   - Built-in Go MCP tools (e.g. self.reminder.*) execute in-process via builtin.
//   - WebView MCP tools (self.get_device_status, self.memory.*, self.phone.*,
//     self.stage.*, etc.) execute over the /ws/amadeus WebSocket via peer.
//   - Changes on either side emit notifications/tools/updated so OmniSession and
//     ChatCompletionsSession hot-refresh their tool schemas without reconnecting.

const (
	wsMCPInitTimeout = 2 * time.Second
	wsMCPListTimeout = 3 * time.Second
	// Confirm-gated tools (read_clipboard, location, dial) wait up to 60s for
	// the user's approval dialog in App.vue.
	wsMCPCallTimeout = 65 * time.Second
)

type wsMCPPeer struct {
	sendEnvelope func(payload json.RawMessage) error

	nextID atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan wsMCPReply

	onToolsChanged func()

	mu           sync.RWMutex
	enabled      bool
	initialized  bool
	staticMemory atomic.Bool
	closed       bool
}

type wsMCPReply struct {
	Result json.RawMessage
	Error  *mcp.RPCError
}

func newWSMCPPeer(sendEnvelope func(payload json.RawMessage) error, onToolsChanged func()) *wsMCPPeer {
	return &wsMCPPeer{
		sendEnvelope:   sendEnvelope,
		pending:        make(map[string]chan wsMCPReply),
		onToolsChanged: onToolsChanged,
	}
}

func (p *wsMCPPeer) setEnabled(on bool) {
	p.mu.Lock()
	p.enabled = on
	p.mu.Unlock()
}

func (p *wsMCPPeer) isEnabled() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.enabled && !p.closed
}

func (p *wsMCPPeer) isInitialized() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.initialized && p.enabled && !p.closed
}

func (p *wsMCPPeer) notifyToolsChanged() {
	if p == nil || !p.isInitialized() {
		return
	}
	if p.onToolsChanged != nil {
		p.onToolsChanged()
	}
}

func (p *wsMCPPeer) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.initialized = false
	p.mu.Unlock()

	p.pendingMu.Lock()
	for k, ch := range p.pending {
		delete(p.pending, k)
		ch <- wsMCPReply{Error: &mcp.RPCError{Code: -32000, Message: "webview mcp peer closed"}}
	}
	p.pendingMu.Unlock()
}

// HandleInbound feeds the raw JSON-RPC payload of an incoming {"type":"mcp"} WS frame.
func (p *wsMCPPeer) HandleInbound(raw json.RawMessage) {
	if p == nil || len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Result json.RawMessage `json:"result"`
		Error  *mcp.RPCError   `json:"error"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	hasID := len(bytes.TrimSpace(msg.ID)) > 0 && string(bytes.TrimSpace(msg.ID)) != "null"
	if msg.Method != "" && !hasID {
		if msg.Method == mcp.MethodNotificationToolsUpdated || msg.Method == mcp.MethodNotificationToolsListChanged {
			if p.onToolsChanged != nil {
				p.onToolsChanged()
			}
		}
		return
	}
	if hasID && msg.Method == "" {
		key := canonicalRPCID(msg.ID)
		p.pendingMu.Lock()
		ch, ok := p.pending[key]
		if ok {
			delete(p.pending, key)
		}
		p.pendingMu.Unlock()
		if ok {
			ch <- wsMCPReply{Result: msg.Result, Error: msg.Error}
		}
	}
}

func (p *wsMCPPeer) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if !p.isEnabled() {
		return nil, errors.New("webview mcp peer unavailable")
	}
	id := p.nextID.Add(1)
	rawReq, err := mcp.NewJSONRPCRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	key := "n:" + strconv.FormatInt(id, 10)
	ch := make(chan wsMCPReply, 1)
	p.pendingMu.Lock()
	if !p.isEnabled() {
		p.pendingMu.Unlock()
		return nil, errors.New("webview mcp peer unavailable")
	}
	p.pending[key] = ch
	p.pendingMu.Unlock()

	if err := p.sendEnvelope(json.RawMessage(rawReq)); err != nil {
		p.pendingMu.Lock()
		delete(p.pending, key)
		p.pendingMu.Unlock()
		return nil, err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	case <-ctx.Done():
		p.pendingMu.Lock()
		delete(p.pending, key)
		p.pendingMu.Unlock()
		return nil, ctx.Err()
	}
}

const appServerMCPVersion = "2.0.0-alpha-6"

func (p *wsMCPPeer) Initialize(ctx context.Context) error {
	if !p.isEnabled() {
		return errors.New("webview mcp peer disabled")
	}
	initCtx, cancel := context.WithTimeout(ctx, wsMCPInitTimeout)
	defer cancel()
	info, err := p.request(initCtx, mcp.MethodInitialize, map[string]any{
		"protocolVersion": mcp.DefaultProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "amadeus-appserver", "version": appServerMCPVersion},
	})
	if err != nil {
		return err
	}
	var hello struct {
		Capabilities struct {
			Experimental struct{ MemoryCatalog string }
		}
	}
	p.staticMemory.Store(json.Unmarshal(info, &hello) == nil && hello.Capabilities.Experimental.MemoryCatalog == "static-v2")
	if notif, nerr := mcp.NewJSONRPCNotification(mcp.MethodNotificationInitialized, map[string]any{}); nerr == nil {
		_ = p.sendEnvelope(json.RawMessage(notif))
	}
	p.mu.Lock()
	if !p.closed {
		p.initialized = true
	}
	p.mu.Unlock()
	return nil
}

func (p *wsMCPPeer) ListTools(ctx context.Context) ([]mcp.Tool, error) {
	if !p.isInitialized() {
		return nil, nil
	}
	listCtx, cancel := context.WithTimeout(ctx, wsMCPListTimeout)
	defer cancel()
	raw, err := p.request(listCtx, mcp.MethodToolsList, map[string]any{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []mcp.Tool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func (p *wsMCPPeer) CallTool(ctx context.Context, name string, args json.RawMessage) (mcp.CallToolResult, error) {
	if !p.isInitialized() {
		return mcp.NewTextResult("webview mcp peer not initialized", true), nil
	}
	callCtx, cancel := context.WithTimeout(ctx, wsMCPCallTimeout)
	defer cancel()
	var parsedArgs any = map[string]any{}
	if trimmed := bytes.TrimSpace(args); len(trimmed) > 0 {
		parsedArgs = json.RawMessage(trimmed)
	}
	raw, err := p.request(callCtx, mcp.MethodToolsCall, map[string]any{
		"name":      name,
		"arguments": parsedArgs,
	})
	if err != nil {
		return mcp.CallToolResult{}, err
	}
	var res mcp.CallToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return mcp.CallToolResult{}, err
	}
	return res, nil
}

func canonicalRPCID(raw json.RawMessage) string {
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

// compositeMCPTransport presents built-in Go MCP tools and per-connection WebView
// MCP tools as one unified mcp.Transport for session.Options.MCP.
type compositeMCPTransport struct {
	bindMemory func(context.Context) context.Context
	builtin    *mcp.Client
	peer       *wsMCPPeer

	recv chan []byte
	done chan struct{}

	unsubBuiltin func()
	closeOnce    sync.Once

	namesMu      sync.RWMutex
	builtinNames map[string]struct{}
}

func newCompositeMCPClient(builtin *mcp.Client, peer *wsMCPPeer, bindMemory func(context.Context) context.Context) (*mcp.Client, func()) {
	tr := &compositeMCPTransport{
		bindMemory:   bindMemory,
		builtin:      builtin,
		peer:         peer,
		recv:         make(chan []byte, 64),
		done:         make(chan struct{}),
		builtinNames: make(map[string]struct{}),
	}
	if builtin != nil {
		tr.unsubBuiltin = builtin.OnToolsChanged(func() {
			tr.emitToolsUpdated()
		})
	}
	if peer != nil {
		peer.onToolsChanged = func() {
			tr.emitToolsUpdated()
		}
	}
	client := mcp.NewClientWithOptions(mcp.ClientOptions{
		Transport: tr,
		Name:      "amadeus-local-bridge",
		Version:   appServerMCPVersion,
		Debounce:  80 * time.Millisecond,
	})
	return client, func() {
		_ = client.Close()
	}
}

func (t *compositeMCPTransport) emitToolsUpdated() {
	notif, err := mcp.NewJSONRPCNotification(mcp.MethodNotificationToolsUpdated, nil)
	if err != nil {
		return
	}
	select {
	case <-t.done:
	case t.recv <- notif:
	default:
	}
}

func (t *compositeMCPTransport) Send(ctx context.Context, msg []byte) error {
	select {
	case <-t.done:
		return errors.New("mcp: composite transport closed")
	default:
	}
	payload := append([]byte(nil), msg...)
	go t.handleRequest(ctx, payload)
	return nil
}

func (t *compositeMCPTransport) Recv() <-chan []byte { return t.recv }

func (t *compositeMCPTransport) Close() error {
	t.closeOnce.Do(func() {
		if t.unsubBuiltin != nil {
			t.unsubBuiltin()
		}
		close(t.done)
	})
	return nil
}

func (t *compositeMCPTransport) reply(raw []byte) {
	select {
	case <-t.done:
	case t.recv <- raw:
	}
}

func marshalMCPResult(id any, result any) ([]byte, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return json.Marshal(mcp.Response{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      id,
		Result:  raw,
	})
}

func marshalMCPError(id any, code int, message string) ([]byte, error) {
	return json.Marshal(mcp.Response{
		JSONRPC: mcp.JSONRPCVersion,
		ID:      id,
		Error:   &mcp.RPCError{Code: code, Message: message},
	})
}

func (t *compositeMCPTransport) handleRequest(ctx context.Context, raw []byte) {
	var req mcp.Request
	if err := json.Unmarshal(raw, &req); err != nil || req.Method == "" {
		return
	}
	if req.ID == nil {
		return
	}

	switch req.Method {
	case mcp.MethodInitialize:
		if t.builtin != nil {
			if name, _, _ := t.builtin.ServerInfo(); name == "" {
				initCtx, cancel := context.WithTimeout(ctx, wsMCPInitTimeout)
				_ = t.builtin.Initialize(initCtx)
				cancel()
			}
		}
		resp, err := marshalMCPResult(req.ID, map[string]any{
			"protocolVersion": mcp.DefaultProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
			"serverInfo":      map[string]any{"name": "amadeus-local-bridge", "version": appServerMCPVersion},
		})
		if err == nil {
			t.reply(resp)
		}

	case mcp.MethodToolsList:
		merged := make([]mcp.Tool, 0, 24)
		seen := make(map[string]struct{}, 24)
		builtinSet := make(map[string]struct{})

		if t.builtin != nil {
			listCtx, cancel := context.WithTimeout(ctx, wsMCPListTimeout)
			tools, err := t.builtin.ListTools(listCtx)
			cancel()
			if err == nil {
				for _, tool := range tools {
					if _, dup := seen[tool.Name]; dup {
						continue
					}
					seen[tool.Name] = struct{}{}
					builtinSet[tool.Name] = struct{}{}
					merged = append(merged, tool)
				}
			}
		}
		t.namesMu.Lock()
		t.builtinNames = builtinSet
		t.namesMu.Unlock()

		if t.peer != nil && t.peer.isInitialized() {
			if webTools, err := t.peer.ListTools(ctx); err == nil {
				for _, tool := range webTools {
					// v2 names belong to the builtin even during list timeouts.
					// Older WebViews attached private text to self.memory.add.
					if contracts.IsTool(tool.Name) || legacyMemory(tool.Name) && !t.peer.staticMemory.Load() {
						continue
					}
					if _, dup := seen[tool.Name]; dup {
						continue
					}
					seen[tool.Name] = struct{}{}
					merged = append(merged, tool)
				}
			}
		}

		resp, err := marshalMCPResult(req.ID, map[string]any{"tools": merged})
		if err == nil {
			t.reply(resp)
		}

	case mcp.MethodToolsCall:
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			if resp, rerr := marshalMCPError(req.ID, -32602, "invalid tools/call params"); rerr == nil {
				t.reply(resp)
			}
			return
		}
		t.namesMu.RLock()
		_, isBuiltin := t.builtinNames[params.Name]
		t.namesMu.RUnlock()

		var (
			res mcp.CallToolResult
			err error
		)
		if contracts.IsTool(params.Name) && (!isBuiltin || t.builtin == nil) {
			_, code := memory.Parse(params.Name, params.Arguments)
			if code == "" {
				code = "NOT_READY"
			}
			res = mcp.MemoryError(code)
		} else if legacyMemory(params.Name) && (t.peer == nil || !t.peer.staticMemory.Load()) {
			res = mcp.MemoryError("FORBIDDEN")
		} else if isBuiltin && t.builtin != nil {
			if contracts.IsTool(params.Name) && t.bindMemory != nil {
				ctx = t.bindMemory(ctx)
			}
			res, err = t.builtin.CallTool(ctx, params.Name, params.Arguments)
		} else if t.peer != nil && t.peer.isInitialized() {
			res, err = t.peer.CallTool(ctx, params.Name, params.Arguments)
		} else if t.builtin != nil {
			res, err = t.builtin.CallTool(ctx, params.Name, params.Arguments)
		} else {
			err = errors.New("tool backend unavailable: " + params.Name)
		}

		if err != nil {
			if resp, rerr := marshalMCPError(req.ID, -32000, err.Error()); rerr == nil {
				t.reply(resp)
			}
			return
		}
		if resp, rerr := marshalMCPResult(req.ID, res); rerr == nil {
			t.reply(resp)
		}

	default:
		if resp, err := marshalMCPError(req.ID, -32601, "method not found: "+req.Method); err == nil {
			t.reply(resp)
		}
	}
}

func legacyMemory(name string) bool {
	return strings.HasPrefix(name, "self.memory.") || name == "memory_add"
}
