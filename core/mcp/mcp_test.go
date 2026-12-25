package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestServerInitializeAndProtocolShape(t *testing.T) {
	srv := NewServer(ServerOptions{
		ServerName:      "amadeus-nsgo",
		ServerVersion:   "1.2.3",
		ProtocolVersion: "2025-06-18",
	})

	// Explicit protocolVersion with unknown vision capability must succeed and echo protocolVersion.
	req, err := NewJSONRPCRequest(1, MethodInitialize, map[string]any{
		"protocolVersion": "2025-03-26",
		"capabilities": map[string]any{
			"vision": map[string]any{"url": "http://127.0.0.1:8989/xiaozhi/api/vision", "token": "tok"},
		},
		"clientInfo": map[string]any{"name": "xiaozhi", "version": "1.0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, ok := srv.HandleJSONRPC(t.Context(), req)
	if !ok {
		t.Fatal("expected initialize reply")
	}
	var resp struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools struct {
					ListChanged bool `json:"listChanged"`
				} `json:"tools"`
			} `json:"capabilities"`
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(reply, &resp); err != nil {
		t.Fatalf("unmarshal reply: %v (%s)", err, reply)
	}
	if resp.JSONRPC != "2.0" || resp.ID != 1 {
		t.Fatalf("unexpected envelope: %+v", resp)
	}
	if resp.Result.ProtocolVersion != "2025-03-26" || !resp.Result.Capabilities.Tools.ListChanged ||
		resp.Result.ServerInfo.Name != "amadeus-nsgo" || resp.Result.ServerInfo.Version != "1.2.3" {
		t.Fatalf("unexpected initialize result: %+v", resp.Result)
	}

	// Missing protocolVersion falls back to default "2025-06-18", string ID echoed verbatim.
	req2, _ := NewJSONRPCRequest("init-2", MethodInitialize, map[string]any{})
	reply2, ok := srv.HandleJSONRPC(t.Context(), req2)
	if !ok {
		t.Fatal("expected reply2")
	}
	var resp2 struct {
		ID     string `json:"id"`
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if err := json.Unmarshal(reply2, &resp2); err != nil {
		t.Fatal(err)
	}
	if resp2.ID != "init-2" || resp2.Result.ProtocolVersion != "2025-06-18" {
		t.Fatalf("unexpected default initialize reply: %s", reply2)
	}
}

func TestServerToolsListGatingAndNotifications(t *testing.T) {
	var gateOn atomic.Bool
	gateOn.Store(true)
	var mcpEnabled atomic.Bool
	mcpEnabled.Store(true)

	reg := NewRegistry()
	srv := NewServer(ServerOptions{
		Registry: reg,
		Enabled:  mcpEnabled.Load,
	})

	var notifications [][]byte
	srv.OnToolsUpdated(func(msg []byte) {
		notifications = append(notifications, msg)
	})

	// Empty list works even before initialize.
	listReq, _ := NewJSONRPCRequest(10, MethodToolsList, map[string]any{})
	rep, ok := srv.HandleJSONRPC(t.Context(), listReq)
	if !ok || !strings.Contains(string(rep), `"tools":[]`) {
		t.Fatalf("empty tools/list = %s (ok=%v)", rep, ok)
	}

	// Register two tools (out of alphabetical order) to verify sorting + notification.
	schema := json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}}}`)
	reg.Register(Tool{Name: "self.z.tool", Description: "z", InputSchema: schema}, nil, func(_ context.Context, _ json.RawMessage) (CallToolResult, error) {
		return NewTextResult("z-ok", false), nil
	})
	reg.Register(Tool{Name: "self.a.tool", Description: "a", InputSchema: schema}, GateFunc(gateOn.Load), func(_ context.Context, _ json.RawMessage) (CallToolResult, error) {
		return NewTextResult("a-ok", false), nil
	})
	if len(notifications) != 2 {
		t.Fatalf("expected 2 notifications after 2 registers, got %d", len(notifications))
	}
	// Verify notification has jsonrpc 2.0, method notifications/tools/updated, and NO id.
	var notifMap map[string]any
	if err := json.Unmarshal(notifications[0], &notifMap); err != nil {
		t.Fatal(err)
	}
	if notifMap["jsonrpc"] != "2.0" || notifMap["method"] != MethodNotificationToolsUpdated {
		t.Fatalf("unexpected notification: %s", notifications[0])
	}
	if _, hasID := notifMap["id"]; hasID {
		t.Fatalf("notification must not contain id: %s", notifications[0])
	}

	// Refresh with no change emits nothing.
	reg.Refresh()
	if len(notifications) != 2 {
		t.Fatalf("Refresh with unchanged hash emitted notification: %d", len(notifications))
	}

	// List returns sorted tools.
	rep, _ = srv.HandleJSONRPC(t.Context(), listReq)
	var listResp struct {
		Result struct {
			Tools []Tool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rep, &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Result.Tools) != 2 || listResp.Result.Tools[0].Name != "self.a.tool" || listResp.Result.Tools[1].Name != "self.z.tool" {
		t.Fatalf("unexpected sorted tools: %+v", listResp.Result.Tools)
	}

	// Flip gate to false -> Refresh emits notification, tool disappears from list and errors on call.
	gateOn.Store(false)
	reg.Refresh()
	if len(notifications) != 3 {
		t.Fatalf("expected notification on gate off, got %d", len(notifications))
	}
	rep, _ = srv.HandleJSONRPC(t.Context(), listReq)
	_ = json.Unmarshal(rep, &listResp)
	if len(listResp.Result.Tools) != 1 || listResp.Result.Tools[0].Name != "self.z.tool" {
		t.Fatalf("gated tool should be hidden: %+v", listResp.Result.Tools)
	}
	callGated, _ := NewJSONRPCRequest(11, MethodToolsCall, map[string]any{"name": "self.a.tool", "arguments": map[string]any{}})
	rep, _ = srv.HandleJSONRPC(t.Context(), callGated)
	if !strings.Contains(string(rep), `-32602`) {
		t.Fatalf("gated tool call should return -32602, got %s", rep)
	}

	// Flip gate back to true -> emits again.
	gateOn.Store(true)
	reg.Refresh()
	if len(notifications) != 4 {
		t.Fatalf("expected notification on gate on, got %d", len(notifications))
	}

	// mcp.enabled=false -> initialize still OK, tools/list empty, tools/call returns isError:true.
	mcpEnabled.Store(false)
	srv.Refresh()
	if len(notifications) != 5 {
		t.Fatalf("expected notification on mcp disabled, got %d", len(notifications))
	}
	initReq, _ := NewJSONRPCRequest(12, MethodInitialize, map[string]any{})
	if rep, ok := srv.HandleJSONRPC(t.Context(), initReq); !ok || !strings.Contains(string(rep), `"serverInfo"`) {
		t.Fatalf("initialize must work when mcp.enabled=false: %s", rep)
	}
	rep, _ = srv.HandleJSONRPC(t.Context(), listReq)
	if !strings.Contains(string(rep), `"tools":[]`) {
		t.Fatalf("tools/list must be empty when mcp.enabled=false: %s", rep)
	}
	callZ, _ := NewJSONRPCRequest(13, MethodToolsCall, map[string]any{"name": "self.z.tool", "arguments": map[string]any{}})
	rep, _ = srv.HandleJSONRPC(t.Context(), callZ)
	if !strings.Contains(string(rep), `"isError":true`) {
		t.Fatalf("tools/call when mcp.enabled=false should return isError:true, got %s", rep)
	}
}

func TestServerErrorsAndNotificationsIgnored(t *testing.T) {
	reg := NewRegistry()
	reg.Register(Tool{
		Name:        "self.fail.boom",
		Description: "fails",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}, nil, func(_ context.Context, _ json.RawMessage) (CallToolResult, error) {
		return CallToolResult{}, errors.New("boom error")
	})
	srv := NewServer(ServerOptions{Registry: reg})

	// Handler error wraps into CallToolResult{isError:true}.
	callFail, _ := NewJSONRPCRequest(1, MethodToolsCall, map[string]any{"name": "self.fail.boom"})
	rep, ok := srv.HandleJSONRPC(t.Context(), callFail)
	if !ok || !strings.Contains(string(rep), `"isError":true`) || !strings.Contains(string(rep), `boom error`) {
		t.Fatalf("handler error reply = %s", rep)
	}

	// Missing tool name -> -32602.
	callNoName, _ := NewJSONRPCRequest(2, MethodToolsCall, map[string]any{})
	rep, ok = srv.HandleJSONRPC(t.Context(), callNoName)
	if !ok || !strings.Contains(string(rep), `-32602`) {
		t.Fatalf("missing name reply = %s", rep)
	}

	// Unknown tool -> -32602.
	callUnknown, _ := NewJSONRPCRequest(3, MethodToolsCall, map[string]any{"name": "self.unknown.x"})
	rep, ok = srv.HandleJSONRPC(t.Context(), callUnknown)
	if !ok || !strings.Contains(string(rep), `-32602`) {
		t.Fatalf("unknown tool reply = %s", rep)
	}

	// Unknown method -> -32601 with "不支持的方法".
	unknownMethod, _ := NewJSONRPCRequest(4, "resources/list", nil)
	rep, ok = srv.HandleJSONRPC(t.Context(), unknownMethod)
	if !ok || !strings.Contains(string(rep), `-32601`) || !strings.Contains(string(rep), "不支持的方法") {
		t.Fatalf("unknown method reply = %s", rep)
	}

	// notifications/initialized produces no reply.
	notif, _ := NewJSONRPCNotification(MethodNotificationInitialized, nil)
	if rep, ok := srv.HandleJSONRPC(t.Context(), notif); ok || len(rep) > 0 {
		t.Fatalf("notification should not reply, got %s", rep)
	}

	// Response (has id, no method) produces no reply.
	if rep, ok := srv.HandleJSONRPC(t.Context(), []byte(`{"jsonrpc":"2.0","id":9,"result":{}}`)); ok || len(rep) > 0 {
		t.Fatalf("response message should not reply, got %s", rep)
	}
}

func TestEnvelopeAndServeEnvelopeRoundTrip(t *testing.T) {
	srv := NewServer(ServerOptions{})
	req, _ := NewJSONRPCRequest(7, MethodToolsList, map[string]any{})
	envBytes, err := EncodeEnvelopeWithSession("sess-42", json.RawMessage(req))
	if err != nil {
		t.Fatal(err)
	}
	env, err := DecodeEnvelope(envBytes)
	if err != nil {
		t.Fatal(err)
	}
	if env.Type != "mcp" || env.SessionID != "sess-42" {
		t.Fatalf("unexpected decoded envelope: %+v", env)
	}
	repEnvBytes, ok, err := srv.ServeEnvelope(t.Context(), envBytes)
	if err != nil || !ok {
		t.Fatalf("ServeEnvelope: ok=%v err=%v", ok, err)
	}
	repEnv, err := DecodeEnvelope(repEnvBytes)
	if err != nil {
		t.Fatal(err)
	}
	if repEnv.SessionID != "sess-42" || !strings.Contains(string(repEnv.Payload), `"tools":[]`) {
		t.Fatalf("unexpected ServeEnvelope reply: %s", repEnvBytes)
	}

	// Invalid envelope type rejected.
	if _, err := DecodeEnvelope([]byte(`{"type":"other","payload":{}}`)); err == nil {
		t.Fatal("expected error for non-mcp envelope type")
	}
	if _, err := DecodeEnvelope([]byte(`{"type":"mcp","payload":[]}`)); err == nil {
		t.Fatal("expected error for non-object envelope payload")
	}
}

func TestClientEndToEndAndDebounceAndCancel(t *testing.T) {
	var gateOn atomic.Bool
	gateOn.Store(true)
	reg := NewRegistry()
	reg.Register(Tool{
		Name:        "self.echo.say",
		Description: "echo",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}},"required":["msg"]}`),
	}, GateFunc(gateOn.Load), func(ctx context.Context, args json.RawMessage) (CallToolResult, error) {
		var in struct {
			Msg string `json:"msg"`
		}
		_ = json.Unmarshal(args, &in)
		if in.Msg == "hang" {
			<-ctx.Done()
			return CallToolResult{}, ctx.Err()
		}
		return NewTextResult("echo:"+in.Msg, false), nil
	})
	srv := NewServer(ServerOptions{Registry: reg, ServerName: "test-srv", ServerVersion: "0.9"})
	client := NewClient(srv)
	defer client.Close()

	if err := client.Initialize(t.Context()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	name, ver, pv := client.ServerInfo()
	if name != "test-srv" || ver != "0.9" || pv != DefaultProtocolVersion {
		t.Fatalf("ServerInfo = (%q,%q,%q)", name, ver, pv)
	}

	tools, err := client.ListTools(t.Context())
	if err != nil || len(tools) != 1 || tools[0].Name != "self.echo.say" {
		t.Fatalf("ListTools = %+v, err=%v", tools, err)
	}

	res, err := client.CallTool(t.Context(), "self.echo.say", json.RawMessage(`{"msg":"hello"}`))
	if err != nil || res.IsError || ResultText(res) != "echo:hello" {
		t.Fatalf("CallTool = %+v, err=%v", res, err)
	}

	// Gate change triggers debounced OnToolsChanged.
	changedCh := make(chan struct{}, 4)
	client.OnToolsChanged(func() {
		changedCh <- struct{}{}
	})
	gateOn.Store(false)
	reg.Refresh()
	select {
	case <-changedCh:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for OnToolsChanged")
	}

	// Context cancellation does not hang.
	gateOn.Store(true)
	reg.Refresh()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = client.CallTool(ctx, "self.echo.say", json.RawMessage(`{"msg":"hang"}`))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

func TestValidateTool(t *testing.T) {
	valid := Tool{
		Name:        "self.reminder.create",
		Description: "desc",
		InputSchema: json.RawMessage(`{
			"type":"object",
			"properties":{
				"body":{"type":"string","description":"text"},
				"tags":{"type":"array","items":{"type":"string"}},
				"repeat":{"type":"string","enum":["once","daily"],"default":"once"}
			},
			"required":["body"]
		}`),
	}
	if err := ValidateTool(valid); err != nil {
		t.Fatalf("valid tool rejected: %v", err)
	}

	badCases := []struct {
		name string
		tool Tool
	}{
		{"bad name", Tool{Name: "bad-name!", InputSchema: valid.InputSchema}},
		{"not object", Tool{Name: "self.a", InputSchema: json.RawMessage(`{"type":"string"}`)}},
		{"unsupported prop key", Tool{Name: "self.a", InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer","minimum":1}}}`)}},
		{"array without items", Tool{Name: "self.a", InputSchema: json.RawMessage(`{"type":"object","properties":{"arr":{"type":"array"}}}`)}},
		{"required missing in props", Tool{Name: "self.a", InputSchema: json.RawMessage(`{"type":"object","properties":{},"required":["missing"]}`)}},
	}
	for _, tc := range badCases {
		if err := ValidateTool(tc.tool); err == nil {
			t.Errorf("%s: expected validation error", tc.name)
		}
	}
}

// TestClientDropsUnsolicitedReverseRequest covers S13: a JSON-RPC request
// (method + id) arriving from the server side is classified as a reverse
// request, logged, and dropped without any reply.
func TestClientDropsUnsolicitedReverseRequest(t *testing.T) {
	recv := make(chan []byte, 4)
	var writes [][]byte
	var mu sync.Mutex
	tr := &captureTransport{recv: recv, onSend: func(b []byte) {
		mu.Lock()
		writes = append(writes, append([]byte(nil), b...))
		mu.Unlock()
	}}
	var logMu sync.Mutex
	var logs []string
	client := NewClientWithOptions(ClientOptions{
		Transport: tr,
		OnLog: func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, format)
			logMu.Unlock()
		},
	})
	defer client.Close()

	// Unsolicited reverse request: method + id in a message from "server".
	recv <- []byte(`{"jsonrpc":"2.0","id":99,"method":"sampling/createMessage","params":{}}`)
	// A normal notification (method, no id) is still accepted.
	recv <- []byte(`{"jsonrpc":"2.0","method":"notifications/tools/updated"}`)
	time.Sleep(80 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	for _, w := range writes {
		t.Fatalf("client must not reply to a reverse request, wrote: %s", w)
	}
	logMu.Lock()
	defer logMu.Unlock()
	if len(logs) == 0 {
		t.Fatal("reverse request should be logged")
	}
}

type captureTransport struct {
	recv   chan []byte
	onSend func([]byte)
}

func (c *captureTransport) Send(_ context.Context, msg []byte) error {
	if c.onSend != nil {
		c.onSend(msg)
	}
	return nil
}
func (c *captureTransport) Recv() <-chan []byte { return c.recv }
func (c *captureTransport) Close() error        { return nil }

// TestClientCloseRefusesConcurrentSubscription covers R-S10: Close commits the
// closed flag, subscriber set and debounce timer under one critical section,
// so a concurrent OnToolsChanged either registers before Close (and is then
// cleared) or observes the closed client and is refused. Either way no
// subscription survives on a closed client and the callback never runs.
func TestClientCloseRefusesConcurrentSubscription(t *testing.T) {
	recv := make(chan []byte, 64)
	tr := &captureTransport{recv: recv}
	for i := 0; i < 50; i++ {
		client := NewClientWithOptions(ClientOptions{Transport: tr, Debounce: time.Nanosecond})
		var fired atomic.Bool
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			client.OnToolsChanged(func() { fired.Store(true) })
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = client.Close()
		}()
		close(start)
		wg.Wait()
		client.cbMu.Lock()
		subs := len(client.toolsSubs)
		closed := client.closed
		client.cbMu.Unlock()
		if !closed {
			t.Fatal("client must be closed")
		}
		if subs != 0 {
			t.Fatalf("subscription survived Close (subs=%d)", subs)
		}
	}
}

// TestClientSubscriptionAfterCloseIsRefused covers R-S10: subscribing after
// Close returns a no-op unsubscribe and never invokes the callback even if a
// late notification arrives.
func TestClientSubscriptionAfterCloseIsRefused(t *testing.T) {
	recv := make(chan []byte, 4)
	client := NewClientWithOptions(ClientOptions{Transport: &captureTransport{recv: recv}, Debounce: time.Nanosecond})
	_ = client.Close()
	var fired atomic.Bool
	unsub := client.OnToolsChanged(func() { fired.Store(true) })
	if unsub == nil {
		t.Fatal("unsubscribe must not be nil")
	}
	unsub()
	recv <- []byte(`{"jsonrpc":"2.0","method":"notifications/tools/updated"}`)
	time.Sleep(30 * time.Millisecond)
	if fired.Load() {
		t.Fatal("callback ran after Close")
	}
}
