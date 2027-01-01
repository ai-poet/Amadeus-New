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

// revisionConfig is a test configuration generation: one immutable object
// published atomically (revision + the two switches), mirroring the shell's
// capabilities snapshot.
type revisionConfig struct {
	rev        int
	mcpEnabled bool
	toolGate   bool
}

// captureSession wires a Server whose Capture pins the published
// *revisionConfig and whose tool gate resolves the generation pinned in the
// request context (falling back to the live snapshot outside a request).
// Captures that happen while no request is armed (the constructor's initial
// hash, gate-driven hashes) never block; an armed capture blocks the request
// in the Capture callback until the test has published the next generation.
type captureSession struct {
	t     *testing.T
	cur   *atomic.Pointer[revisionConfig]
	srv   *Server
	armed atomic.Bool
	got   chan struct{}
	goon  chan struct{}
}

func newCaptureSession(t *testing.T, initial revisionConfig) *captureSession {
	cs := &captureSession{t: t, cur: &atomic.Pointer[revisionConfig]{}, got: make(chan struct{}), goon: make(chan struct{})}
	cs.cur.Store(&initial)
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	reg := NewRegistry()
	reg.Register(Tool{Name: "sample", Description: "sample", InputSchema: schema},
		PinningGate(func(gen any, pinned bool) bool {
			if pinned {
				if rc, ok := gen.(*revisionConfig); ok && rc != nil {
					return rc.toolGate
				}
			}
			return cs.cur.Load().toolGate
		}),
		func(context.Context, json.RawMessage) (CallToolResult, error) {
			return NewTextResult("called", false), nil
		})
	cs.srv = NewServer(ServerOptions{
		Registry: reg,
		Capture: func() any {
			rc := cs.cur.Load()
			if cs.armed.CompareAndSwap(true, false) {
				close(cs.got)
				<-cs.goon
			}
			return rc
		},
		EnabledCtx: func(ctx context.Context) bool {
			if gen, ok := Pinned(ctx); ok {
				if rc, isRC := gen.(*revisionConfig); isRC && rc != nil {
					return rc.mcpEnabled
				}
			}
			return cs.cur.Load().mcpEnabled
		},
	})
	return cs
}

// request runs req, publishes next (one atomic Store, flipping both switches)
// right after the request captured its generation, then lets the request
// finish and restores after so later constructor reads stay decodable.
func (cs *captureSession) request(req []byte, next, after *revisionConfig) []byte {
	cs.got = make(chan struct{})
	cs.goon = make(chan struct{})
	cs.armed.Store(true)
	var rep []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		rep, _ = cs.srv.HandleJSONRPC(context.Background(), req)
	}()
	<-cs.got
	cs.cur.Store(next)
	close(cs.goon)
	<-done
	if after != nil {
		cs.cur.Store(after)
	}
	return rep
}

// TestServerCapturePinsOneGenerationPerRequest covers review-r5 B1 at the MCP
// layer: with Capture configured, tools/list and tools/call resolve
// mcp.enabled and every tool gate from ONE captured generation. A config
// published right after the capture (i.e. mid-request) is invisible to that
// request — the reply is the complete old state, never a mixture that never
// existed as a published config.
func TestServerCapturePinsOneGenerationPerRequest(t *testing.T) {
	states := []revisionConfig{
		{rev: 1, mcpEnabled: true, toolGate: true},
		{rev: 2, mcpEnabled: false, toolGate: false},
		{rev: 3, mcpEnabled: false, toolGate: true},
		{rev: 4, mcpEnabled: true, toolGate: false},
	}
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	callReq, _ := NewJSONRPCRequest(2, MethodToolsCall, map[string]any{"name": "sample", "arguments": map[string]any{}})
	for _, state := range states {
		next := revisionConfig{rev: state.rev + 100, mcpEnabled: !state.mcpEnabled, toolGate: !state.toolGate}
		cs := newCaptureSession(t, state)

		// tools/list: pinned to state while next is published mid-request.
		listRep := cs.request(listReq, &next, &state)
		var resp struct {
			Result struct {
				Tools []Tool `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(listRep, &resp); err != nil {
			t.Fatalf("decode: %v (%s)", err, listRep)
		}
		names := ""
		for _, tl := range resp.Result.Tools {
			names += tl.Name + ","
		}
		want := ""
		if state.mcpEnabled && state.toolGate {
			want = "sample,"
		}
		if names != want {
			t.Fatalf("state %+v: tools/list mixed generations across a mid-request publish: got %q want %q (rep=%s)", state, names, want, listRep)
		}

		// tools/call: pinned to next while state is published mid-request.
		back := revisionConfig{rev: state.rev + 200, mcpEnabled: state.mcpEnabled, toolGate: state.toolGate}
		cs.cur.Store(&next)
		callRep := cs.request(callReq, &back, &state)
		wantCalled := next.mcpEnabled && next.toolGate
		if got := strings.Contains(string(callRep), "called"); got != wantCalled {
			t.Fatalf("state %+v: tools/call mixed generations: called=%v want=%v (rep=%s)", next, got, wantCalled, callRep)
		}
		if !wantCalled {
			// Refused because the pinned generation has mcp.enabled=false
			// (isError result) or the gate closed (-32602 unknown tool).
			refused := strings.Contains(string(callRep), "isError") || strings.Contains(string(callRep), "-32602")
			if !refused {
				t.Fatalf("state %+v: refused tools/call must be an error reply: %s", next, callRep)
			}
		}
	}

	// After a publish lands (one atomic Store), the next request sees the
	// whole new config — never a partial one.
	{
		cs := newCaptureSession(t, states[0])
		for _, check := range []struct {
			st   revisionConfig
			want string
		}{
			{states[3], `"tools":[]`},      // mcp on, gate off
			{states[2], `"tools":[]`},      // mcp off, gate on
			{states[0], `"name":"sample"`}, // both on
		} {
			cs.cur.Store(&check.st)
			if rep, _ := cs.srv.HandleJSONRPC(t.Context(), listReq); !strings.Contains(string(rep), check.want) {
				t.Fatalf("published config %+v must list %s: %s", check.st, check.want, rep)
			}
		}
	}
}

// TestSnapshotHashIsDeterministic covers review-r6 S3: SnapshotHash and a
// no-change server Refresh hash the SORTED visible tool list, so repeated
// calls are stable and never emit spurious notifications/tools/updated.
func TestSnapshotHashIsDeterministic(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	reg := NewRegistry()
	for _, name := range []string{"self.c.tool", "self.a.tool", "self.b.tool"} {
		reg.Register(Tool{Name: name, Description: name, InputSchema: schema}, nil, func(context.Context, json.RawMessage) (CallToolResult, error) {
			return NewTextResult("ok", false), nil
		})
	}
	reg.Refresh() // settle the registry's recorded snapshot
	first := reg.SnapshotHash()
	for i := 0; i < 200; i++ {
		if got := reg.SnapshotHash(); got != first {
			t.Fatalf("SnapshotHash changed between calls (%d): %s != %s", i, got, first)
		}
	}
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	gen := srv.ToolsGeneration()
	for i := 0; i < 200; i++ {
		srv.Refresh()
	}
	if n := notifications.Load(); n != 0 {
		t.Fatalf("Refresh with an unchanged visible set must not notify: %d", n)
	}
	if g := srv.ToolsGeneration(); g != gen {
		t.Fatalf("Refresh with an unchanged visible set must not bump the generation: %d -> %d", gen, g)
	}
}

// TestRegisterReminderToolsGateTypes covers review-r6 S5: unsupported gate
// types must not fail open; a named func() bool type is rejected loudly
// instead of silently registering ungated tools.
func TestRegisterReminderToolsGateTypes(t *testing.T) {
	backend := &fakeReminderBackend{now: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC), items: map[string]ReminderItem{}}
	type namedGate func() bool
	off := namedGate(func() bool { return false })
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("an unsupported gate type must panic, not register an always-enabled gate")
			}
		}()
		RegisterReminderTools(NewRegistry(), backend, off)
	}()
	// The supported forms still work: func() bool and a Gater.
	for _, gate := range []any{func() bool { return false }, GateFunc(func() bool { return false }), PinningGate(func(any, bool) bool { return false }), nil} {
		reg := NewRegistry()
		RegisterReminderTools(reg, backend, gate)
		if gate == nil {
			if len(NewServer(ServerOptions{Registry: reg}).visibleTools(t.Context())) != 3 {
				t.Fatalf("nil gate must register ungated tools")
			}
			continue
		}
		if got := len(NewServer(ServerOptions{Registry: reg}).visibleTools(t.Context())); got != 0 {
			t.Fatalf("gate %T returning false must hide the reminder tools: %d visible", gate, got)
		}
	}
}

// TestServerPublishRecordingIsOrderedByPublish covers review-r8 B1: a publish
// records its visible tool set in one call (CommitPublish), in publish order
// (the publisher's lock), and the announcement is deferred to Finish. The
// recorded baseline therefore always follows publish order and the next real
// switch is announced without any "repair" Refresh.
func TestServerPublishRecordingIsOrderedByPublish(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(true)
	reg := NewRegistry()
	reg.Register(Tool{Name: "sample", Description: "sample", InputSchema: schema}, GateFunc(gate.Load),
		func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh() // align on the initial visible state (the tool is visible)
	gen := srv.ToolsGeneration()
	notif := notifications.Load()
	// Publish A -> B (gate off). Nothing is announced until Finish.
	gate.Store(false)
	commit := srv.CommitPublish()
	if notifications.Load() != notif {
		t.Fatalf("CommitPublish must not notify before Finish: %d", notifications.Load())
	}
	commit.Finish()
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("publish to B must be announced: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()

	// Publish B -> A (gate on) immediately afterwards.
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("publish back to A must be announced: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()

	// The next REAL switch to B must be announced (no repair Refresh needed).
	gate.Store(false)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the next real switch to B was swallowed: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()

	// A Registry-driven change: a second tool hidden at registration, then its
	// gate opens and the registry notifies the server via OnChange.
	var gate2 atomic.Bool
	reg.Register(Tool{Name: "second", Description: "second", InputSchema: schema}, GateFunc(gate2.Load),
		func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	if srv.ToolsGeneration() != gen || notifications.Load() != notif {
		t.Fatalf("registering a hidden tool must not change anything: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gate2.Store(true)
	reg.Refresh()
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("a Registry-driven change must be recorded: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()
	reg.Refresh() // no visible change: nothing
	if srv.ToolsGeneration() != gen || notifications.Load() != notif {
		t.Fatalf("a no-change registry refresh must not notify: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	// A publish that changes nothing visible records nothing and announces
	// nothing; a zero PublishCommit.Finish is a no-op.
	finishCommit(srv.CommitPublish())
	finishCommit(PublishCommit{})
	if srv.ToolsGeneration() != gen || notifications.Load() != notif {
		t.Fatalf("unchanged publish must be a no-op: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}

	// Replay: a FINISHED commit (its Finish called again later) never
	// re-records and never notifies again; the baseline stays coherent and
	// the next real switch is announced (generation AND notification count).
	// The gate is opened first so that oldCommit is a real emitted commit.
	gate.Store(true)
	oldCommit := srv.CommitPublish()
	if notifications.Load() != notif {
		t.Fatalf("CommitPublish must not notify before Finish: %d -> %d", notif, notifications.Load())
	}
	oldCommit.Finish() // first Finish: exactly one notification
	if notifications.Load() != notif+1 || srv.ToolsGeneration() != gen+1 {
		t.Fatalf("first Finish must announce once: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()
	gate.Store(false)
	finishCommit(srv.CommitPublish()) // back to hidden: exactly one more recording
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the switch back to hidden must be announced once: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()
	// Replay: the same PublishCommit finished again (and a copy of it).
	oldCommit.Finish()
	cp := oldCommit
	cp.Finish()
	if srv.ToolsGeneration() != gen {
		t.Fatalf("re-finishing an old commit must not change the recorded generation: %d -> %d", gen, srv.ToolsGeneration())
	}
	if notifications.Load() != notif {
		t.Fatalf("re-finishing a finished commit must not notify again: %d -> %d", notif, notifications.Load())
	}
	gate.Store(true)
	finishCommit(srv.CommitPublish()) // the real switch is still announced
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the real switch after a replayed finish must be announced: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
}

// TestCommitPublishHoldsEvalMuDuringEvaluation covers review-r9 B1 and
// review-r10 S1: a publish evaluates AND records inside one evalMu critical
// section, so a separate evaluation (here a Registry.Refresh -> Server.Refresh)
// cannot run its evaluation while the publish is paused inside its own
// evaluation: the concurrent Capture count must stay at 1 while the publish is
// paused. The pause is claimed with a CAS (not sync.Once, which would
// serialise the other Capture and hide a wrong lock order).
func TestCommitPublishHoldsEvalMuDuringEvaluation(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(true)
	reg := NewRegistry()
	reg.Register(Tool{Name: "sample", Description: "sample", InputSchema: schema}, GateFunc(gate.Load),
		func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	var arm atomic.Bool
	paused := make(chan struct{})
	release := make(chan struct{})
	var captures atomic.Int32
	srv := NewServer(ServerOptions{
		Registry: reg,
		Capture: func() any {
			captures.Add(1)
			if arm.CompareAndSwap(true, false) {
				close(paused)
				<-release
			}
			return nil
		},
	})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh() // settle (arm is still false)
	genA, notifA := srv.ToolsGeneration(), notifications.Load()

	arm.Store(true)
	before := captures.Load()
	type res struct{ c PublishCommit }
	commitDone := make(chan res, 1)
	go func() { commitDone <- res{srv.CommitPublish()} }()
	<-paused
	// The publish is paused inside its Capture, holding evalMu. A concurrent
	// evaluation (the registry's Refresh notifies the server via OnMutate)
	// must NOT reach its own Capture — it blocks on evalMu. If the publish
	// evaluated outside evalMu, the second Capture would run now and
	// increment the counter.
	gate.Store(false)
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		reg.Refresh()
	}()
	select {
	case <-refreshDone:
		t.Fatal("a registry Refresh completed while the publish was inside its evalMu section")
	case <-time.After(100 * time.Millisecond):
	}
	if got := captures.Load(); got != before+1 {
		t.Fatalf("a second evaluation ran while the publish was inside its evalMu section: capture calls=%d (want %d)", got, before+1)
	}
	close(release)
	commit := <-commitDone
	commit.c.Finish()
	<-refreshDone
	// Both evaluations are done: the publish captured the state after the gate
	// flip (B, the live state); the queued Refresh agrees (one recording).
	if srv.ToolsGeneration() != genA+1 || notifications.Load() != notifA+1 {
		t.Fatalf("the publish and the queued Refresh must agree on the new state: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), genA+1, notifications.Load(), notifA+1)
	}
	// The next real switch back to A is announced again.
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != genA+2 || notifications.Load() != notifA+2 {
		t.Fatalf("the next real switch must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), genA+2, notifications.Load(), notifA+2)
	}
}

// TestRegistryBaselineLagDoesNotSwallowServerChange covers review-r10 B1: the
// registry's own visibility baseline and the server's baseline can diverge (a
// publish records the server baseline without touching the registry's). A
// registry change that the registry de-duplicates (registry baseline already
// matches) must still reconcile the server: the server subscribes to every
// registry mutation (OnMutate -> Refresh).
func TestRegistryBaselineLagDoesNotSwallowServerChange(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	reg := NewRegistry()
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	register := func() {
		reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(gate.Load),
			func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	}
	register() // x registered, hidden
	srv.Refresh()
	baseGen, baseNotif := srv.ToolsGeneration(), notifications.Load()

	// 1. The publish opens the gate: the server records x visible, the
	//    registry's own baseline is still {x hidden} == {} (registry never
	//    saw it change).
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != baseGen+1 || notifications.Load() != baseNotif+1 {
		t.Fatalf("publish to visible x must be announced: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif := srv.ToolsGeneration(), notifications.Load()
	// 2. An independent unregister removes x: the registry's baseline was {}
	//    and is still {} so the registry's change listener stays silent; the
	//    server must learn that x is gone.
	reg.Unregister("x")
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the unregister must be recorded by the server: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()
	// 3. Re-registering the same tool (gate still open) makes x visible again:
	//    this must be announced — the baseline was x-visible before step 2,
	//    step 2 recorded the removal, so step 3 is a real change.
	register()
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("re-registering the visible tool must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
}

// TestServerRefreshDoesNotHoldLockDuringCapture covers review-r7 S4: the
// configuration Capture (and gates) run outside the Server mutex, so a
// Capture callback calling a public Server method (ToolsGeneration) cannot
// deadlock — in Refresh and in CommitPublish.
func TestServerRefreshDoesNotHoldLockDuringCapture(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	reg := NewRegistry()
	reg.Register(Tool{Name: "sample", Description: "sample", InputSchema: schema}, nil,
		func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	var srv *Server
	var captureCalls atomic.Int32
	srv = NewServer(ServerOptions{
		Registry: reg,
		Capture: func() any {
			captureCalls.Add(1)
			// A re-entrant public call from the Capture callback: must not
			// block on the Server mutex (the constructor's own first Capture
			// runs before srv is assigned).
			if s := srv; s != nil {
				_ = s.ToolsGeneration()
			}
			return nil
		},
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Refresh()
		srv.Refresh()
		finishCommit(srv.CommitPublish())
		_ = srv.VisibleHash()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("capture locked by a Server method (evaluated under the Server mutex)")
	}
	if captureCalls.Load() < 4 {
		t.Fatalf("Capture must be consulted for the live evaluations: %d", captureCalls.Load())
	}
}

// finishCommit calls Finish on an inline-returned PublishCommit.
func finishCommit(p PublishCommit) { p.Finish() }

// TestServedButUnrecordedListingStillAnnouncesChange covers review-r11/r12/r13
// B1: a tools/list request reads a state the baseline does not reflect (the
// shell published it, CommitPublish has not run). Reading alone does not
// announce; the state is remembered and the next record compares against it:
// when the read state disappears before any recording (a dynamic tool is
// unregistered), the reconciliation announces the change once.
func TestServedButUnrecordedListingStillAnnouncesChange(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false) // X hidden
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(gate.Load),
		func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	list := func() string {
		rep, _ := srv.HandleJSONRPC(context.Background(), listReq)
		return string(rep)
	}
	// Settle on the empty list (the baseline).
	if !strings.Contains(list(), `"tools":[]`) {
		t.Fatal("expected the empty list")
	}
	srv.Refresh()
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	// The switch opens, but nothing is recorded yet; a tools/list request
	// reads X. Reading alone does not announce.
	gate.Store(true)
	if !strings.Contains(list(), `"name":"x"`) {
		t.Fatal("expected the served list to contain x")
	}
	if srv.ToolsGeneration() != gen0 || notifications.Load() != notif0 {
		t.Fatalf("a read of an unrecorded state does not announce by itself: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	// The dynamic tool disappears before anything recorded it: the next
	// evaluation sees the state that was read (X) versus the live state
	// (empty) and announces the change once.
	reg.Unregister("x")
	if srv.ToolsGeneration() != gen0+1 || notifications.Load() != notif0+1 {
		t.Fatalf("the read X -> gone change must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen0+1, notifications.Load(), notif0+1)
	}
	gen1, notif1 := srv.ToolsGeneration(), notifications.Load()
	if !strings.Contains(list(), `"tools":[]`) {
		t.Fatal("the live list must be empty again")
	}
	srv.Refresh()
	if srv.ToolsGeneration() != gen1 || notifications.Load() != notif1 {
		t.Fatalf("a plain Refresh after the reconciliation must be a no-op: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
}

// TestLateResponseAfterEveryReconciliationIsAnnounced covers review-r13 B1: a
// tools/list response is produced after the state it read (X) has vanished and
// been recorded (the empty state). The late response announces a re-list once
// (the client holds X) but does NOT roll the baseline back to X: the next real
// change to X is still announced, and repeated reads of the same late state
// are silent.
func TestLateResponseAfterEveryReconciliationIsAnnounced(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	var arm atomic.Bool
	inRead := make(chan struct{})
	release := make(chan struct{})
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		if arm.CompareAndSwap(true, false) {
			// Sample the gate value when the pause is claimed: the request
			// will return this state when it resumes.
			v := gate.Load()
			close(inRead)
			<-release
			return v
		}
		return gate.Load()
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh()
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	// The state is {x} and recorded.
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	gen1, notif1 := srv.ToolsGeneration(), notifications.Load()
	if gen1 != gen0+1 || notif1 != notif0+1 {
		t.Fatalf("setup: showing x must be recorded: gen=%d notifications=%d", gen1, notif1)
	}
	// The request reads X; its gate evaluation pauses after sampling the value.
	arm.Store(true)
	var rep []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq(1))
	}()
	<-inRead
	// While the request is paused, the state flips to empty and is recorded.
	gate.Store(false)
	srv.Refresh()
	if srv.ToolsGeneration() != gen1+1 || notifications.Load() != notif1+1 {
		t.Fatalf("setup: the flip must be recorded: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen2, notif2 := srv.ToolsGeneration(), notifications.Load()
	// Release the request: it returns the {x} it read (late).
	close(release)
	<-done
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the state it read: %s", rep)
	}
	// The late response announces a re-list once (gen+1, one notification).
	if srv.ToolsGeneration() != gen2+1 || notifications.Load() != notif2+1 {
		t.Fatalf("the late response's stale state must be announced once: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen2+1, notifications.Load(), notif2+1)
	}
	gen3, notif3 := srv.ToolsGeneration(), notifications.Load()
	// The baseline was NOT rolled back: the next real change to X is announced
	// (this is the regression review-r13 B1 caught: the old code set the
	// baseline to X in the late response and then swallowed this change).
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen3+1 || notifications.Load() != notif3+1 {
		t.Fatalf("the real change after a late response must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen3+1, notifications.Load(), notif3+1)
	}
	// A plain Refresh of the recorded live state is silent.
	gen4, notif4 := srv.ToolsGeneration(), notifications.Load()
	srv.Refresh()
	if srv.ToolsGeneration() != gen4 || notifications.Load() != notif4 {
		t.Fatalf("a plain Refresh must be silent: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
}

func listReq(id int) []byte {
	r, _ := NewJSONRPCRequest(id, MethodToolsList, map[string]any{})
	return r
}

// TestNewServerAlignsAfterInstallingRegistryListeners covers the construction
// window of review-r11 B1: the registry listeners are installed BEFORE the
// first visible hash is taken. The first Capture samples the OLD (hidden)
// state and then pauses; the registry change lands while that capture is
// being taken: the registry's Refresh notifies the server's listener, which
// blocks on evalMu until the alignment recorded the hidden baseline, then
// records (and announces) the visible state. Under the old order (first hash
// taken before the listeners exist) that notification never happens and the
// server stays on the hidden baseline.
//
// The test observes the registration side-effect deterministically: the gate
// is a function that samples the value and then blocks on the first call, so
// the hidden value is guaranteed to be what the alignment sees.
func TestNewServerAlignsAfterInstallingRegistryListeners(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	inGate := make(chan struct{})
	releaseGate := make(chan struct{})
	var arm atomic.Bool // armed only after the Register call below returns
	var gateOnce sync.Once
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		v := gate.Load() // sampled BEFORE the pause: the old (hidden) state
		if arm.Load() {
			gateOnce.Do(func() {
				close(inGate)
				<-releaseGate
			})
		}
		return v
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	arm.Store(true)
	srvCh := make(chan *Server, 1)
	go func() {
		srvCh <- NewServer(ServerOptions{Registry: reg})
	}()
	<-inGate
	// The alignment has sampled the hidden state and is paused inside the
	// capture (under evalMu). The registry change lands now.
	gate.Store(true)
	refreshed := make(chan struct{})
	go func() {
		defer close(refreshed)
		reg.Refresh()
	}()
	// Give the Refresh goroutine a moment to reach its (blocked) notification;
	// releasing the gate lets the alignment finish and the queued Refresh run.
	time.Sleep(20 * time.Millisecond)
	close(releaseGate)
	srv := <-srvCh
	<-refreshed
	// The alignment recorded the hidden baseline; the queued registry Refresh
	// then reconciled and recorded the visible state (announced once).
	if srv.ToolsGeneration() != 1 {
		t.Fatalf("the construction-window change must be recorded after the alignment: gen=%d want 1", srv.ToolsGeneration())
	}
	// The next flip is announced as a new change.
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	gate.Store(false)
	srv.Refresh()
	if notifications.Load() != 1 {
		t.Fatalf("the flip after the construction-window change must be announced: notifications=%d", notifications.Load())
	}
}

// TestLateResponseDoesNotRollBackTheBaseline covers review-r13 B1: a late
// tools/list response (state X read, X then went away and Y was recorded)
// announces a re-list WITHOUT making X the baseline again: the next real
// change back to X is still announced, and a repeated read of the same late
// state is silent (it was already announced).
func TestLateResponseDoesNotRollBackTheBaseline(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	var arm atomic.Bool
	inRead := make(chan struct{})
	release := make(chan struct{})
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		if arm.CompareAndSwap(true, false) {
			v := gate.Load()
			close(inRead)
			<-release
			return v
		}
		return gate.Load()
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh()
	// Record {x}.
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	// The request reads {x} and pauses.
	arm.Store(true)
	var rep []byte
	done := make(chan struct{})
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	go func() {
		defer close(done)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inRead
	// While paused, the state flips to empty and is recorded.
	gate.Store(false)
	srv.Refresh()
	genAfterFlip, notifAfterFlip := srv.ToolsGeneration(), notifications.Load()
	close(release)
	<-done
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the state it read: %s", rep)
	}
	// The late response announces once.
	if srv.ToolsGeneration() != genAfterFlip+1 || notifications.Load() != notifAfterFlip+1 {
		t.Fatalf("the late response must announce once: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), genAfterFlip+1, notifications.Load(), notifAfterFlip+1)
	}
	gen, notif := srv.ToolsGeneration(), notifications.Load()
	// The next real change to {x} (a publish) is announced: the late response
	// did not roll the baseline back to {x}.
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the real change after a late response must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
	// Repeated reads of the now-recorded state are silent.
	gen2, notif2 := srv.ToolsGeneration(), notifications.Load()
	if _, _ = srv.HandleJSONRPC(context.Background(), listReq); srv.ToolsGeneration() != gen2 || notifications.Load() != notif2 {
		t.Fatalf("reading the recorded state must be silent: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
}

// TestLateResponseAnnouncesWithoutRollingBack covers review-r13 B1 and
// review-r14 S3: a request that pinned the OLD state X, reads X after a
// recorded change to the empty state happened, must announce a re-list once
// itself (the publish that recorded the change already notified once but was
// before this read), and the baseline stays the recorded state: the next real
// change back to X is announced too.
//
// The late request runs in its own goroutine and is paused inside the read
// (its gate sampled the value before the pause) while the change is recorded
// by a publish in the main goroutine.
func TestLateResponseAnnouncesWithoutRollingBack(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	var arm atomic.Bool
	inRead := make(chan struct{})
	release := make(chan struct{})
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		if arm.CompareAndSwap(true, false) {
			v := gate.Load()
			close(inRead)
			<-release
			return v
		}
		return gate.Load()
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh()
	gate.Store(true)
	finishCommit(srv.CommitPublish()) // record X and announce
	gen, notif := srv.ToolsGeneration(), notifications.Load()

	// The request starts reading X and pauses inside the gate evaluation.
	arm.Store(true)
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	var rep []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inRead
	// A publish records the empty state (one announcement), while the request
	// is paused holding X.
	gate.Store(false)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("setup: the flip must be recorded once: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()
	close(release)
	<-done
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the state it read: %s", rep)
	}
	// The late response announces once (from its own goroutine), without
	// rolling the baseline back to X.
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the late response must announce once: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
	gen, notif = srv.ToolsGeneration(), notifications.Load()
	// Reopening (the real change back to X) is announced: the baseline is the
	// recorded empty state, not the late response's X.
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the real change back to X must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
}

// TestPublishFinishWithoutListenersDoesNotLeak covers review-r14 B2: a publish
// that recorded a change without any listener still settles when Finish is
// called (the depth bookkeeping must not leak); a listener registered
// afterwards sees the next real change.
func TestPublishFinishWithoutListenersDoesNotLeak(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(gate.Load),
		func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	srv.Refresh()
	// A real change with NO listener registered, properly finished.
	gate.Store(true)
	srv.CommitPublish().Finish()
	gen1 := srv.ToolsGeneration()
	if gen1 != 1 {
		t.Fatalf("expected one recorded change: gen=%d", gen1)
	}
	// Later a listener appears; its next real change is announced.
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	gate.Store(false)
	srv.Refresh()
	if srv.ToolsGeneration() != gen1+1 || notifications.Load() != 1 {
		t.Fatalf("the change after late subscription must be announced: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
}

// TestNoopRefreshDuringReadDoesNotAnnounce covers review-r13 S2: a no-op
// Refresh that runs while a tools/list request is reading the same unchanged
// state must not announce anything or bump the generation.
func TestNoopRefreshDuringReadDoesNotAnnounce(t *testing.T) {
	// Empty registry: the visible set is always empty.
	reg := NewRegistry()
	var armed atomic.Bool
	inRead := make(chan struct{})
	release := make(chan struct{})
	// A capture that pauses the first evaluation after setup: used to make the
	// request overlap a no-op Refresh deterministically.
	// (No Capture needed: an empty registry means every evaluation is a no-op;
	// the overlap is arranged by pausing the request's own read via a gate on
	// a dummy tool that stays hidden.)
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	reg.Register(Tool{Name: "hidden", Description: "hidden", InputSchema: schema}, GateFunc(func() bool {
		if armed.CompareAndSwap(true, false) {
			close(inRead)
			<-release
			return false
		}
		return false
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh()
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	armed.Store(true)
	var rep []byte
	done := make(chan struct{})
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	go func() {
		defer close(done)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inRead
	// A no-op Refresh runs while the request is paused.
	srv.Refresh()
	close(release)
	<-done
	if !strings.Contains(string(rep), `"tools":[]`) {
		t.Fatalf("the list must be empty: %s", rep)
	}
	if srv.ToolsGeneration() != gen0 || notifications.Load() != notif0 {
		t.Fatalf("a no-op Refresh across a read must not announce: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen0, notifications.Load(), notif0)
	}
}

// TestLateReadAfterCaptureSeesRecordedChange covers review-r14 B1: the change
// counter is sampled BEFORE the configuration is captured, so a request that
// pinned the old generation (X visible) and reads after a recorded change to
// the empty state sees that recorded change and announces its stale response
// itself (once). The baseline is not rolled back.
func TestLateReadAfterCaptureSeesRecordedChange(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var live atomic.Int32 // 1: X visible, 0: hidden
	live.Store(1)
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, PinningGate(func(gen any, pinned bool) bool {
		if pinned {
			if v, ok := gen.(*int32); ok && v != nil {
				return *v == 1
			}
		}
		return live.Load() == 1
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	genX := int32(1)
	// The Capture pauses armed requests and returns the X generation (pinned).
	inCapture := make(chan struct{})
	release := make(chan struct{})
	var armed atomic.Bool
	srv := NewServer(ServerOptions{
		Registry: reg,
		Capture: func() any {
			if armed.CompareAndSwap(true, false) {
				close(inCapture)
				<-release
				return &genX
			}
			return live.Load()
		},
	})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh()
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	// The request samples seq (before the Capture) and pauses in the Capture.
	armed.Store(true)
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	var rep []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inCapture
	// A publish records the empty state while the request is paused.
	live.Store(0)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen0+1 || notifications.Load() != notif0+1 {
		t.Fatalf("setup: the flip must be recorded once: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	gen, notif := srv.ToolsGeneration(), notifications.Load()
	close(release)
	<-done
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the pinned state X: %s", rep)
	}
	// The response holds X while the recorded baseline is empty: it announces
	// itself once (the counter was sampled before the Capture, so the recorded
	// change is seen).
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the late response must announce once: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
}

// TestLateReadDuringInFlightEvaluation covers review-r15 B1 (in-flight
// evaluation): the request samples completedSeq while an evaluation is in
// progress; the evaluation records a change (or a no-op) and completes during
// the read; the response then holds a state that is not the baseline. Because
// the completion counter moved, the response announces itself once.
func TestLateReadDuringInFlightEvaluation(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	// The gate samples its value and may pause once (armed per phase): used to
	// hold the list request's read inside the evaluation.
	var armGate atomic.Bool
	inGate := make(chan struct{})
	releaseGate := make(chan struct{})
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		if armGate.CompareAndSwap(true, false) {
			v := gate.Load() // sampled
			close(inGate)
			<-releaseGate
			return v
		}
		return gate.Load()
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	inCapture := make(chan struct{})
	releaseCapture := make(chan struct{})
	var armCapture atomic.Bool
	srv := NewServer(ServerOptions{
		Registry: reg,
		Capture: func() any {
			if armCapture.CompareAndSwap(true, false) {
				close(inCapture)
				<-releaseCapture
			}
			return nil
		},
	})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	gate.Store(true)
	srv.Refresh() // baseline X
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	// 1) The evaluation starts and pauses in its Capture (beginEval taken, the
	//    evaluation has NOT completed yet).
	armCapture.Store(true)
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		srv.Refresh()
	}()
	<-inCapture
	// 2) The list request starts while the evaluation is in progress: it
	//    samples completedSeq (unchanged), reads the gate (X) and pauses in
	//    the gate evaluation after sampling.
	armGate.Store(true)
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	var rep []byte
	listDone := make(chan struct{})
	go func() {
		defer close(listDone)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inGate
	// 3) The paused evaluation must not block the request's read: the
	//    evaluation is let go FIRST and it records... it reads the gate too!
	//    (refresh's visibleHash evaluates the gate; armGate was claimed by the
	//    list read) -> the refresh reads gate=false? No: the flip happens now.
	gate.Store(false)
	// Let the evaluation complete: it will read the gate itself — with
	// armGate already claimed by the list's read it passes through and reads
	// the flipped value (E): it records E as a change.
	close(releaseCapture)
	<-refreshDone
	gen1, notif1 := srv.ToolsGeneration(), notifications.Load()
	if gen1 != gen0+1 || notif1 != notif0+1 {
		t.Fatalf("setup: the in-flight evaluation must record the flip once: gen=%d (base %d) notifications=%d (base %d)",
			gen1, gen0, notif1, notif0)
	}
	// 4) Now release the list's read: it returns X (sampled) while the
	//    baseline is E and the completion counter moved (the evaluation
	//    finished during the read): the response announces itself once.
	close(releaseGate)
	<-listDone
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the state it sampled: %s", rep)
	}
	if srv.ToolsGeneration() != gen1+1 || notifications.Load() != notif1+1 {
		t.Fatalf("the late response must announce after the in-flight evaluation: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen1+1, notifications.Load(), notif1+1)
	}
	gen, notif := srv.ToolsGeneration(), notifications.Load()
	// The baseline stays the recorded E: the next real change to X is announced.
	gate.Store(true)
	finishCommit(srv.CommitPublish())
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the real change after the late response must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
}

// TestLateReadDuringInFlightNoopEvaluationAnnounces covers review-r15 B1 (the
// in-flight evaluation turns out to be a no-op): the list request samples
// completedSeq while an evaluation is in progress and reads X (paused in the
// gate after sampling); the state vanishes before the evaluation reads it, so
// the evaluation records nothing; the response then returns X. The completion
// counter moved during the read, so the response announces once — no
// evaluation ever recorded the state.
func TestLateReadDuringInFlightNoopEvaluationAnnounces(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	// The list's read pauses in the gate after sampling the value (X).
	inGate := make(chan struct{})
	releaseGate := make(chan struct{})
	var armGate atomic.Bool
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		if armGate.CompareAndSwap(true, false) {
			v := gate.Load()
			close(inGate)
			<-releaseGate
			return v
		}
		return gate.Load()
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	inCapture := make(chan struct{})
	releaseCapture := make(chan struct{})
	var armCapture atomic.Bool
	srv := NewServer(ServerOptions{
		Registry: reg,
		Capture: func() any {
			if armCapture.CompareAndSwap(true, false) {
				close(inCapture)
				<-releaseCapture
			}
			return nil
		},
	})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh() // baseline empty
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	// 1) An evaluation starts and pauses in its Capture (not completed).
	armCapture.Store(true)
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		srv.Refresh()
	}()
	<-inCapture
	// 2) The list reads X (the gate shows X for the read) and pauses.
	gate.Store(true)
	armGate.Store(true)
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	var rep []byte
	listDone := make(chan struct{})
	go func() {
		defer close(listDone)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inGate
	// 3) The state vanishes before the evaluation reads it: the evaluation
	//    reads the closed gate and records nothing (a no-op), yet completes.
	gate.Store(false)
	close(releaseCapture)
	<-refreshDone
	if srv.ToolsGeneration() != gen0 || notifications.Load() != notif0 {
		t.Fatalf("setup: the in-flight evaluation must be a no-op: gen=%d notifications=%d", srv.ToolsGeneration(), notifications.Load())
	}
	// 4) Release the list's read: it returns X while the baseline is empty and
	//    the completion counter moved: the response announces once.
	close(releaseGate)
	<-listDone
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the state it sampled: %s", rep)
	}
	if srv.ToolsGeneration() != gen0+1 || notifications.Load() != notif0+1 {
		t.Fatalf("the late response must announce once (no-op in-flight evaluation): gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen0+1, notifications.Load(), notif0+1)
	}
}

// TestTwoIndependentLateRoundsAnnounceTwice covers review-r15 B1 and
// review-r17 S6: two CONSECUTIVE independent late rounds (no recorded change
// between them; each round's evaluation is a no-op) each announce their own
// stale-state notice: +1 per round, and nothing in between.
func TestTwoIndependentLateRoundsAnnounceTwice(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false)
	// One pausing gate shared by both rounds; each round arms it for its read
	// and supplies fresh channels.
	var mu sync.Mutex
	arm := false
	var inRead, release chan struct{}
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		mu.Lock()
		pausing := arm
		if pausing {
			arm = false
		}
		inR, rel := inRead, release
		mu.Unlock()
		v := gate.Load() // sampled
		if pausing {
			close(inR)
			<-rel
		}
		return v
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh() // baseline empty
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	round := func(label string, wantGen uint64, n int32) {
		t.Helper()
		mu.Lock()
		arm = true
		inRead = make(chan struct{})
		release = make(chan struct{})
		inR, rel := inRead, release
		mu.Unlock()
		gate.Store(true) // X shows for the read
		var rep []byte
		done := make(chan struct{})
		go func() {
			defer close(done)
			rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
		}()
		<-inR
		gate.Store(false) // X vanishes before any evaluation sees it...
		srv.Refresh()     // ...so this evaluation is a no-op that completes during the read
		if srv.ToolsGeneration() != wantGen {
			t.Errorf("%s: the no-op round must not record: gen=%d want %d", label, srv.ToolsGeneration(), wantGen)
		}
		close(rel)
		<-done
		if !strings.Contains(string(rep), `"name":"x"`) {
			t.Errorf("%s: the request must return the state it sampled: %s", label, rep)
		}
		if srv.ToolsGeneration() != wantGen+1 || notifications.Load() != n+1 {
			t.Errorf("%s: the late response must announce once: gen=%d want %d notifications=%d want %d",
				label, srv.ToolsGeneration(), wantGen+1, notifications.Load(), n+1)
		}
	}
	round("round1", gen0, notif0)
	round("round2", gen0+1, notif0+1)
	// And the next real change is announced once.
	gate.Store(true)
	srv.Refresh()
	if srv.ToolsGeneration() != gen0+3 || notifications.Load() != notif0+3 {
		t.Fatalf("the next real change must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen0+3, notifications.Load(), notif0+3)
	}
}

// TestOlderEvaluationDoesNotConsumeFreshRead covers review-r17 B1: the request
// reads X after a no-op evaluation already completed, then an evaluation that
// started BEFORE the read (it sampled the old empty state E) completes while
// the request is in noteServed. The response announces once and remembers X;
// the older evaluation must NOT consume X (it started before X was read).
// Later X is really removed: the removal is announced.
func TestOlderEvaluationDoesNotConsumeFreshRead(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(false) // E
	// The evaluation that pauses has sampled the gate itself: its gate callback
	// returns the *sampled* value (reading gate once and pausing after that).
	var armEval, armGate atomic.Bool
	inEval := make(chan struct{})
	releaseEval := make(chan struct{})
	inGate := make(chan struct{})
	releaseGate := make(chan struct{})
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		v := gate.Load()
		if armGate.CompareAndSwap(true, false) {
			close(inGate)
			<-releaseGate
			return v
		}
		if armEval.CompareAndSwap(true, false) {
			// The evaluation's sample: v is the old state (E). Pause, then
			// return the sampled v for this evaluation.
			close(inEval)
			<-releaseEval
			return v
		}
		return gate.Load()
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh() // settle E (1)
	srv.Refresh() // (1) a no-op evaluation completes
	// (2) The evaluation starts and its gate callback samples E and pauses.
	armEval.Store(true)
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		srv.Refresh()
	}()
	<-inEval
	// (3) X becomes visible; the request reads X and pauses in the gate.
	gate.Store(true)
	armGate.Store(true)
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	var rep []byte
	listDone := make(chan struct{})
	go func() {
		defer close(listDone)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inGate
	// (4) Release the request: it returns X; noteServed waits for the open
	//     evaluation.
	close(releaseGate)
	time.Sleep(20 * time.Millisecond)
	// (5) The older evaluation completes with its sampled E (a no-op). It must
	//     not consume the fresh X.
	close(releaseEval)
	<-refreshDone
	<-listDone
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the live X: %s", rep)
	}
	gen, notif := srv.ToolsGeneration(), notifications.Load()
	// (6) X is really removed: the removal must be announced.
	gate.Store(false)
	srv.Refresh()
	if srv.ToolsGeneration() != gen+1 || notifications.Load() != notif+1 {
		t.Fatalf("the real removal of X must be announced (the older evaluation must not consume X): gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen+1, notifications.Load(), notif+1)
	}
}

// TestLateAnnouncementThenPlainRefreshIsSilent covers review-r17 S5: after a
// late response announced its stale state, a plain Refresh of the unchanged
// live state must not announce again (the stale state was already announced;
// the next real change is still announced).
func TestLateAnnouncementThenPlainRefreshIsSilent(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{}}`)
	var gate atomic.Bool
	gate.Store(true) // X visible
	var arm atomic.Bool
	inRead := make(chan struct{})
	release := make(chan struct{})
	reg := NewRegistry()
	reg.Register(Tool{Name: "x", Description: "x", InputSchema: schema}, GateFunc(func() bool {
		if arm.CompareAndSwap(true, false) {
			v := gate.Load() // sampled: X
			close(inRead)
			<-release
			return v
		}
		return gate.Load()
	}), func(context.Context, json.RawMessage) (CallToolResult, error) { return NewTextResult("ok", false), nil })
	srv := NewServer(ServerOptions{Registry: reg})
	var notifications atomic.Int32
	srv.OnToolsUpdated(func([]byte) { notifications.Add(1) })
	srv.Refresh() // baseline X
	gen0, notif0 := srv.ToolsGeneration(), notifications.Load()

	// The request reads X (paused in the gate) then returns it.
	arm.Store(true)
	listReq, _ := NewJSONRPCRequest(1, MethodToolsList, map[string]any{})
	var rep []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		rep, _ = srv.HandleJSONRPC(context.Background(), listReq)
	}()
	<-inRead
	// The state flips to empty and is recorded (1 notification).
	gate.Store(false)
	srv.Refresh()
	gen1, notif1 := srv.ToolsGeneration(), notifications.Load()
	if gen1 != gen0+1 || notif1 != notif0+1 {
		t.Fatalf("setup: the flip must be recorded once: gen=%d notifications=%d", gen1, notif1)
	}
	close(release)
	<-done
	if !strings.Contains(string(rep), `"name":"x"`) {
		t.Fatalf("the request must return the state it sampled: %s", rep)
	}
	// The late response announces once.
	if srv.ToolsGeneration() != gen1+1 || notifications.Load() != notif1+1 {
		t.Fatalf("the late response must announce once: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen1+1, notifications.Load(), notif1+1)
	}
	gen2, notif2 := srv.ToolsGeneration(), notifications.Load()
	// A plain Refresh of the unchanged (empty) live state is silent: the stale
	// state was already announced.
	srv.Refresh()
	srv.Refresh()
	if srv.ToolsGeneration() != gen2 || notifications.Load() != notif2 {
		t.Fatalf("a plain Refresh after the late announcement must be silent: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen2, notifications.Load(), notif2)
	}
	// The next real change (X comes back) is still announced.
	gate.Store(true)
	srv.Refresh()
	if srv.ToolsGeneration() != gen2+1 || notifications.Load() != notif2+1 {
		t.Fatalf("the next real change must be announced: gen=%d want %d notifications=%d want %d",
			srv.ToolsGeneration(), gen2+1, notifications.Load(), notif2+1)
	}
}

func TestBeforeCallBindsHandlerInputAndCancellation(t *testing.T) {
	r := NewRegistry()
	original := json.RawMessage(`{"id":"first"}`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	r.Register(Tool{Name: "self.reminder.cancel", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)}, nil, func(_ context.Context, args json.RawMessage) (CallToolResult, error) {
		calls++
		if string(args) != `{"id":"first"}` {
			t.Fatal("changed after consent", string(args))
		}
		return CallToolResult{}, nil
	})
	r.BeforeCall = func(_ context.Context, _ string, args json.RawMessage) (CallToolResult, bool) {
		copy(original, []byte(`{"id":"other"}`))
		if calls > 0 {
			cancel()
		}
		return CallToolResult{}, true
	}
	if _, err := r.Call(ctx, "self.reminder.cancel", original); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Call(ctx, "self.reminder.cancel", original); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
}
