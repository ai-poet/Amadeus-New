package appserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

func TestWSLocalMCPBridgeMergesBuiltinAndWebViewTools(t *testing.T) {
	// Built-in Go MCP server with one reminder tool.
	reg := mcp.NewRegistry()
	var builtinCalls int
	var mu sync.Mutex
	reg.Register(
		mcp.Tool{
			Name:        "self.reminder.create",
			Description: "create local reminder",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}}}`),
		},
		nil,
		func(_ context.Context, args json.RawMessage) (mcp.CallToolResult, error) {
			mu.Lock()
			builtinCalls++
			mu.Unlock()
			return mcp.NewTextResult("builtin-ok:"+string(args), false), nil
		},
	)
	builtinSrv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	builtinClient := mcp.NewClient(builtinSrv)
	defer func() { _ = builtinClient.Close() }()

	mcpReadyCh := make(chan *mcp.Client, 1)
	h, err := NewHandler(Options{
		SessionOptions: session.Options{MCP: builtinClient},
		SessionStarter: func(_ context.Context, req SessionRequest, out transport.ServerTransport) (Session, error) {
			select {
			case mcpReadyCh <- req.MCP:
			default:
			}
			return newFakeSession(out), nil
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	defer h.CloseAll()

	srv := httptest.NewServer(h)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/xiaozhi/v1"
	socket, _, err := websocket.DefaultDialer.DialContext(t.Context(), wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	conn := testWSConn{socket}
	var reader sync.WaitGroup
	defer reader.Wait()
	defer conn.Close()

	// Send hello advertising features.mcp = true.
	if err := conn.WriteJSON(map[string]any{
		"type":     "hello",
		"features": map[string]any{"mcp": true},
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}

	var compositeClient *mcp.Client
	select {
	case compositeClient = <-mcpReadyCh:
	case <-time.After(wsTestTimeout):
		t.Fatal("timed out waiting for SessionStarter")
	}
	if compositeClient == nil {
		t.Fatal("expected non-nil composite req.MCP")
	}

	if err := compositeClient.Initialize(context.Background()); err != nil {
		t.Fatalf("composite Initialize: %v", err)
	}
	toolsChangedCh := make(chan struct{}, 8)
	unsub := compositeClient.OnToolsChanged(func() {
		select {
		case toolsChangedCh <- struct{}{}:
		default:
		}
	})
	defer unsub()

	// Run simulated WebView McpEndpoint responder on the client socket.
	var webViewCalls int
	var writeMu sync.Mutex
	writeWS := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}

	var gotHello bool
	reader.Go(func() {
		for {
			_, raw, rerr := conn.ReadMessage()
			if rerr != nil {
				return
			}
			var env struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == "hello" {
				mu.Lock()
				gotHello = true
				mu.Unlock()
				continue
			}
			if env.Type != "mcp" {
				continue
			}
			var rpc struct {
				ID     any             `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(env.Payload, &rpc) != nil || rpc.ID == nil {
				continue
			}
			switch rpc.Method {
			case mcp.MethodInitialize:
				_ = writeWS(map[string]any{
					"type": "mcp",
					"payload": map[string]any{
						"jsonrpc": "2.0",
						"id":      rpc.ID,
						"result": map[string]any{
							"protocolVersion": mcp.DefaultProtocolVersion,
							"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}, "experimental": map[string]any{"memoryCatalog": "static-v2"}},
							"serverInfo":      map[string]any{"name": "webview-test", "version": "1.0.0"},
						},
					},
				})
			case mcp.MethodToolsList:
				_ = writeWS(map[string]any{
					"type": "mcp",
					"payload": map[string]any{
						"jsonrpc": "2.0",
						"id":      rpc.ID,
						"result": map[string]any{
							"tools": []map[string]any{
								{"name": "memory_delete", "description": "legacy delete all", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
								{
									"name":        "self.get_device_status",
									"description": "read foreground window and device status",
									"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
								},
								{
									"name":        "self.memory.add",
									"description": "append permanent memory",
									"inputSchema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"content": map[string]any{"type": "string"},
										},
									},
								},
								{
									// Duplicate of builtin: builtin must win without collision.
									"name":        "self.reminder.create",
									"description": "webview duplicate",
									"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
								},
							},
						},
					},
				})
			case mcp.MethodToolsCall:
				var p struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				}
				_ = json.Unmarshal(rpc.Params, &p)
				mu.Lock()
				webViewCalls++
				mu.Unlock()
				_ = writeWS(map[string]any{
					"type": "mcp",
					"payload": map[string]any{
						"jsonrpc": "2.0",
						"id":      rpc.ID,
						"result": map[string]any{
							"content": []map[string]any{
								{"type": "text", "text": "webview-ok:" + p.Name + ":" + string(p.Arguments)},
							},
							"isError": false,
						},
					},
				})
			}
		}
	})

	// Wait for post-hello WebView MCP initialization notification.
	select {
	case <-toolsChangedCh:
	case <-time.After(wsTestTimeout):
		t.Fatal("timed out waiting for OnToolsChanged after WebView MCP initialize")
	}

	mu.Lock()
	helloOK := gotHello
	mu.Unlock()
	if !helloOK {
		t.Fatal("expected hello frame before MCP handshake")
	}

	// Composite tools/list must include both built-in and WebView tools (deduplicated).
	tools, err := compositeClient.ListTools(context.Background())
	if err != nil {
		t.Fatalf("composite ListTools: %v", err)
	}
	names := make(map[string]int, len(tools))
	for _, tl := range tools {
		names[tl.Name]++
	}
	for _, want := range []string{"self.reminder.create", "self.get_device_status", "self.memory.add"} {
		if names[want] != 1 {
			t.Fatalf("tool %q count = %d, want 1 (tools=%+v)", want, names[want], names)
		}
	}

	if names["memory_delete"] != 0 {
		t.Fatal("legacy peer must never own a reserved tool")
	}
	for input, want := range map[string]string{
		`{}`:                 "INVALID_ARGUMENT",
		`{"agent_id":"old"}`: "INVALID_ARGUMENT",
		`{"requestId":"request_12345678","path":"memories/topics/a.md","ifRevision":1}`: "NOT_READY",
	} {
		blocked, e := compositeClient.CallTool(context.Background(), "memory_delete", json.RawMessage(input))
		if e != nil || !blocked.IsError || !strings.Contains(mcp.ResultText(blocked), want) {
			t.Fatalf("routed reserved name to stale peer: %v %v", blocked, e)
		}
	}

	// Built-in tool routes in-process.
	resBuiltin, err := compositeClient.CallTool(context.Background(), "self.reminder.create", json.RawMessage(`{"title":"Dr Pepper"}`))
	if err != nil {
		t.Fatalf("call builtin tool: %v", err)
	}
	if resBuiltin.IsError || len(resBuiltin.Content) == 0 || !strings.Contains(resBuiltin.Content[0].Text, "builtin-ok:") {
		t.Fatalf("unexpected builtin tool result: %+v", resBuiltin)
	}

	// WebView tool routes over /ws/amadeus MCP envelope.
	resWeb, err := compositeClient.CallTool(context.Background(), "self.get_device_status", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("call webview tool: %v", err)
	}
	if resWeb.IsError || len(resWeb.Content) == 0 || !strings.Contains(resWeb.Content[0].Text, "webview-ok:self.get_device_status") {
		t.Fatalf("unexpected webview tool result: %+v", resWeb)
	}

	mu.Lock()
	gotBuiltin, gotWeb := builtinCalls, webViewCalls
	mu.Unlock()
	if gotBuiltin != 1 || gotWeb != 1 {
		t.Fatalf("call counts builtin=%d webview=%d, want 1, 1", gotBuiltin, gotWeb)
	}

	// Standard MCP notifications/tools/list_changed from WebView fans out OnToolsChanged.
	for len(toolsChangedCh) > 0 {
		<-toolsChangedCh
	}
	if err := writeWS(map[string]any{
		"type": "mcp",
		"payload": map[string]any{
			"jsonrpc": "2.0",
			"method":  mcp.MethodNotificationToolsListChanged,
		},
	}); err != nil {
		t.Fatalf("write list_changed notification: %v", err)
	}
	select {
	case <-toolsChangedCh:
	case <-time.After(wsTestTimeout):
		t.Fatal("timed out waiting for OnToolsChanged after notifications/tools/list_changed")
	}
}

func TestWSLocalMCPBridgeGracefulWithoutMCPFeature(t *testing.T) {
	reg := mcp.NewRegistry()
	reg.Register(
		mcp.Tool{
			Name:        "self.reminder.list",
			Description: "list reminders",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		},
		nil,
		func(_ context.Context, _ json.RawMessage) (mcp.CallToolResult, error) {
			return mcp.NewTextResult("[]", false), nil
		},
	)
	builtinClient := mcp.NewClient(mcp.NewServer(mcp.ServerOptions{Registry: reg}))
	defer func() { _ = builtinClient.Close() }()

	mcpReadyCh := make(chan *mcp.Client, 1)
	h, err := NewHandler(Options{
		SessionOptions: session.Options{MCP: builtinClient},
		SessionStarter: func(_ context.Context, req SessionRequest, out transport.ServerTransport) (Session, error) {
			mcpReadyCh <- req.MCP
			return newFakeSession(out), nil
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	defer h.CloseAll()

	srv := httptest.NewServer(h)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/xiaozhi/v1"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetWriteDeadline(time.Now().Add(wsTestTimeout))
	// Hello without features.mcp -> server must not send unsolicited MCP frames.
	if err := conn.WriteJSON(map[string]any{"type": "hello"}); err != nil {
		t.Fatalf("write hello: %v", err)
	}

	var compositeClient *mcp.Client
	select {
	case compositeClient = <-mcpReadyCh:
	case <-time.After(wsTestTimeout):
		t.Fatal("timed out waiting for SessionStarter")
	}

	_ = conn.SetReadDeadline(time.Now().Add(wsTestTimeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read hello reply: %v", err)
	}
	var first map[string]any
	if err := json.Unmarshal(raw, &first); err != nil || first["type"] != "hello" {
		t.Fatalf("first server frame = %s, want type=hello", string(raw))
	}

	// Ensure no unsolicited type:"mcp" frame arrives.
	_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, extra, rerr := conn.ReadMessage(); rerr == nil {
		t.Fatalf("unexpected frame without features.mcp: %s", string(extra))
	}

	if err := compositeClient.Initialize(context.Background()); err != nil {
		t.Fatalf("composite Initialize: %v", err)
	}
	tools, err := compositeClient.ListTools(context.Background())
	if err != nil {
		t.Fatalf("composite ListTools: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "self.reminder.list" {
		t.Fatalf("tools = %+v, want only self.reminder.list", tools)
	}
}
