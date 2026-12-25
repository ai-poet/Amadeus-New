package session

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/session/intent"
)

type omniFakeTool struct {
	name      string
	arguments string
}

func (f *omniFakeTool) Info(context.Context) (*intent.ToolInfo, error) {
	return &intent.ToolInfo{Name: f.name, Description: "fake tool"}, nil
}

func (f *omniFakeTool) InvokableRun(ctx context.Context, arguments string) (string, error) {
	f.arguments = arguments
	return "tool output", nil
}

func TestExecuteOmniToolUsesExposedSnapshot(t *testing.T) {
	fake := &omniFakeTool{name: "visible"}
	output, err := executeOmniTool(context.Background(), map[string]intent.InvokableTool{"visible": fake}, "visible", `{"value":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if output != "tool output" || fake.arguments != `{"value":1}` {
		t.Fatalf("工具输出 = %q，参数 = %q", output, fake.arguments)
	}
}

func TestExecuteOmniToolRejectsUnexposedName(t *testing.T) {
	_, err := executeOmniTool(context.Background(), map[string]intent.InvokableTool{}, "hidden", `{}`)
	if err == nil {
		t.Fatal("未曝光工具必须返回错误")
	}
}

func TestLoadOmniToolsFromLocalMCPClientAndRefresh(t *testing.T) {
	var gateOn atomic.Bool
	gateOn.Store(true)
	var gotArgs string

	reg := mcp.NewRegistry()
	reg.Register(mcp.Tool{
		Name:        "self.reminder.create",
		Description: "create reminder",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"},"in_minutes":{"type":"integer"}},"required":["body"]}`),
	}, mcp.GateFunc(gateOn.Load), func(_ context.Context, args json.RawMessage) (mcp.CallToolResult, error) {
		gotArgs = string(args)
		return mcp.NewTextResult(`{"ok":true,"id":"r-1"}`, false), nil
	})
	srv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	client := mcp.NewClient(srv)
	defer client.Close()

	s := &ChatSession{
		ctx:       t.Context(),
		mcpClient: client,
	}
	tools, defs, err := s.loadOmniTools(t.Context())
	if err != nil {
		t.Fatalf("loadOmniTools: %v", err)
	}
	if len(defs) != 1 || defs[0].Name != "self_reminder_create" || defs[0].Type != "function" {
		t.Fatalf("unexpected definitions: %+v", defs)
	}
	s.setOmniTools(tools, defs)

	out, err := executeOmniTool(t.Context(), s.currentOmniTools(), "self_reminder_create", `{"body":"喝水","in_minutes":1}`)
	if err != nil {
		t.Fatalf("executeOmniTool: %v", err)
	}
	if !strings.Contains(out, `"ok":true`) || !strings.Contains(gotArgs, `"喝水"`) {
		t.Fatalf("unexpected call result=%q args=%q", out, gotArgs)
	}

	// Gate flips off -> notifications/tools/updated -> OnToolsChanged -> refresh removes tool.
	refreshed := make(chan struct{}, 2)
	client.OnToolsChanged(func() {
		s.refreshOmniTools(t.Context())
		refreshed <- struct{}{}
	})
	gateOn.Store(false)
	reg.Refresh()

	select {
	case <-refreshed:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for MCP tools refresh")
	}
	if len(s.currentOmniTools()) != 0 {
		t.Fatalf("expected 0 tools after gate off, got %+v", s.currentOmniTools())
	}
	// A failed push must not mark the empty snapshot as applied: a later refresh
	// with the same hash is retried instead of being skipped.
	if need, _ := s.toolsNeedPush(); !need {
		t.Fatal("empty snapshot should still need a push without an omni session")
	}
}

type failingInitTransport struct {
	recv chan []byte
}

func (f *failingInitTransport) Send(_ context.Context, _ []byte) error {
	return errors.New("handshake failed")
}
func (f *failingInitTransport) Recv() <-chan []byte { return f.recv }
func (f *failingInitTransport) Close() error        { return nil }

func TestLoadOmniToolsDegradesGracefullyOnInitializeFailure(t *testing.T) {
	tr := &failingInitTransport{recv: make(chan []byte)}
	client := mcp.NewClientWithOptions(mcp.ClientOptions{Transport: tr})
	defer client.Close()

	s := &ChatSession{ctx: t.Context(), mcpClient: client}
	tools, defs, err := s.loadOmniTools(t.Context())
	if err != nil {
		t.Fatalf("initialize failure must not return error: %v", err)
	}
	if len(tools) != 0 || len(defs) != 0 {
		t.Fatalf("expected empty tools on initialize failure, got %d / %d", len(tools), len(defs))
	}
}

// TestOnToolsChangedFansOutToMultipleSubscribers covers S9: one shared MCP
// client with several sessions subscribing; closing one must not clear the
// others' subscriptions.
func TestOnToolsChangedFansOutToMultipleSubscribers(t *testing.T) {
	var gateOn atomic.Bool
	gateOn.Store(true)
	reg := mcp.NewRegistry()
	reg.Register(mcp.Tool{
		Name:        "self.echo",
		Description: "echo",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}, mcp.GateFunc(gateOn.Load), func(ctx context.Context, args json.RawMessage) (mcp.CallToolResult, error) {
		return mcp.NewTextResult("ok", false), nil
	})
	srv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	client := mcp.NewClient(srv)
	defer client.Close()

	a := make(chan struct{}, 4)
	b := make(chan struct{}, 4)
	unsubA := client.OnToolsChanged(func() { a <- struct{}{} })
	client.OnToolsChanged(func() { b <- struct{}{} })

	gateOn.Store(false)
	reg.Refresh()
	for _, ch := range []chan struct{}{a, b} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("both subscribers must receive notifications/tools/updated")
		}
	}

	// Removing A's subscription must leave B subscribed.
	unsubA()
	gateOn.Store(true)
	reg.Refresh()
	select {
	case <-b:
	case <-time.After(time.Second):
		t.Fatal("subscriber B lost its subscription after A unsubscribed")
	}
	select {
	case <-a:
		t.Fatal("unsubscribed A must not receive further notifications")
	case <-time.After(150 * time.Millisecond):
	}
}

// TestUpdateToolsEmptySendsExplicitEmptyToolsField verifies that clearing the
// tool list (last MCP tool disabled) puts an explicit `"tools":[]` on the wire.
// omni.SessionConfig.Tools is `json:"tools,omitempty"`, so a typed
// UpdateSession(empty) would omit the field entirely.
func TestUpdateToolsEmptySendsExplicitEmptyToolsField(t *testing.T) {
	cfg := omni.DefaultQwenSessionConfig(true, "", "")
	cfg.Instructions = diaryTestBase
	cfg.TurnDetection.CreateResponse = new(bool)
	cfg.Tools = []omni.Tool{{Type: "function", Name: "self_reminder_create"}}
	session, events, conn := startFakeQwenOmniSessionWithConfig(t, OmniSessionConfig{
		Session: cfg, TurnTimeout: 5 * time.Second,
	})

	// Non-empty refresh keeps using the typed session.update with tools listed.
	if err := session.UpdateTools([]omni.Tool{{Type: "function", Name: "self_reminder_create"}}); err != nil {
		t.Fatal(err)
	}
	withTools := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	if !strings.Contains(string(withTools["session"]), "self_reminder_create") {
		t.Fatalf("session.update with tools lost the tool: %s", withTools["session"])
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})

	// Empty refresh must carry "tools":[] explicitly.
	if err := session.UpdateTools(nil); err != nil {
		t.Fatal(err)
	}
	cleared := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	var sess map[string]json.RawMessage
	if err := json.Unmarshal(cleared["session"], &sess); err != nil {
		t.Fatalf("unmarshal cleared session.update: %v", err)
	}
	rawTools, ok := sess["tools"]
	if !ok {
		t.Fatalf("cleared session.update has no tools field: %s", cleared["session"])
	}
	if strings.TrimSpace(string(rawTools)) != "[]" {
		t.Fatalf("cleared session.update tools = %s, want []", rawTools)
	}
	if len(sess) != 1 {
		t.Fatalf("clear update should only carry tools, got %s", cleared["session"])
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})

	// A later non-empty refresh still lists tools again.
	if err := session.UpdateTools([]omni.Tool{{Type: "function", Name: "self_reminder_list"}}); err != nil {
		t.Fatal(err)
	}
	again := readRealtimeEvent(t, events, omni.EventSessionUpdate)
	if !strings.Contains(string(again["session"]), "self_reminder_list") {
		t.Fatalf("re-added tool missing: %s", again["session"])
	}
}
