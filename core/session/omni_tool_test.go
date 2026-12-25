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
