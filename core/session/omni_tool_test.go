package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/session/intent"
	"github.com/ai-poet/amadeus-system-new/core/transport"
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

type fakeMCPScreenBackend struct {
	res mcp.ScreenCaptureResult
}

func (f fakeMCPScreenBackend) CaptureScreen(context.Context, mcp.ScreenCaptureParams) (mcp.ScreenCaptureResult, error) {
	return f.res, nil
}

func TestMCPToolImageResultAttachesCompressedJPEGToSession(t *testing.T) {
	// Return an oversized PNG (>190KiB) from self.screen.capture to verify
	// attachToolImage compresses it to <=190KiB JPEG and queues it in videoFrameBuffer.
	largePNG := makeLargeTestPNG(t, 1024, 600)
	if len(largePNG) <= omniInputImageMaxBytes {
		t.Fatalf("fixture PNG must exceed %d bytes, got %d", omniInputImageMaxBytes, len(largePNG))
	}

	reg := mcp.NewRegistry()
	mcp.RegisterScreenTools(reg, fakeMCPScreenBackend{
		res: mcp.ScreenCaptureResult{
			ImageBase64: base64.StdEncoding.EncodeToString(largePNG),
			MIME:        "image/png",
			Width:       1024,
			Height:      600,
			Bytes:       len(largePNG),
			CapturedAt:  "2026-12-29T12:00:00Z",
		},
	}, nil)
	srv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	client := mcp.NewClient(srv)
	defer client.Close()

	s := &ChatSession{ctx: t.Context(), mcpClient: client}
	tools, defs, err := s.loadOmniTools(t.Context())
	if err != nil {
		t.Fatalf("loadOmniTools: %v", err)
	}
	if len(defs) != 1 || defs[0].Name != "self_screen_capture" {
		t.Fatalf("unexpected screen tool defs: %+v", defs)
	}
	s.setOmniTools(tools, defs)

	out, err := executeOmniTool(t.Context(), s.currentOmniTools(), "self_screen_capture", `{"question":"看看报错"}`)
	if err != nil {
		t.Fatalf("executeOmniTool: %v", err)
	}
	if !strings.Contains(out, `"ok":true`) || !strings.Contains(out, `"includedInContext":true`) {
		t.Fatalf("unexpected tool text output: %s", out)
	}

	frames := s.takeCachedVideoFrames()
	if len(frames) != 1 {
		t.Fatalf("expected 1 cached screenshot frame, got %d", len(frames))
	}
	raw, _, ok := decodeVideoFrame(frames[0].Image)
	if !ok {
		t.Fatal("cached frame is not valid base64")
	}
	if len(raw) == 0 || len(raw) > omniInputImageMaxBytes {
		t.Fatalf("cached screenshot size = %d, want 1..%d", len(raw), omniInputImageMaxBytes)
	}
	if _, err := jpeg.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("cached screenshot is not valid JPEG: %v", err)
	}
}

func TestChatCompletionsSessionScreenCaptureAttachesImageToNextRoundOnly(t *testing.T) {
	tinyPNG := makeLargeTestPNG(t, 32, 24)
	jpegBytes, err := compressOmniImage(tinyPNG, omniInputImageMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(jpegBytes)
	_ = sha256.Sum256(jpegBytes)

	reg := mcp.NewRegistry()
	mcp.RegisterScreenTools(reg, fakeMCPScreenBackend{
		res: mcp.ScreenCaptureResult{
			ImageBase64: b64,
			MIME:        "image/jpeg",
			Width:       32,
			Height:      24,
			Bytes:       len(jpegBytes),
			CapturedAt:  "2026-12-29T12:00:00Z",
		},
	}, nil)
	mcpSrv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	mcpClient := mcp.NewClient(mcpSrv)
	defer mcpClient.Close()

	var reqMu sync.Mutex
	var round int
	var secondRoundBody string
	rt := chatRTFunc(func(r *http.Request) (*http.Response, error) {
		bodyBytes, _ := io.ReadAll(r.Body)
		reqMu.Lock()
		round++
		cur := round
		if cur == 2 {
			secondRoundBody = string(bodyBytes)
		}
		reqMu.Unlock()
		if cur == 1 {
			sse := strings.Join([]string{
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_screen","type":"function","function":{"name":"self_screen_capture","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
				`data: [DONE]`,
				``,
			}, "\n")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		}
		sse := strings.Join([]string{
			`data: {"choices":[{"delta":{"content":"我看到你的屏幕啦！"},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
			``,
		}, "\n")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})

	doneCh := make(chan struct{}, 2)
	cfg := config.UConfig{
		SystemPrompt: "你是红莉栖。",
		Llm: config.LlmConfig{
			Provider: "openai_chat",
			Model:    "vision-chat",
			Config: map[string]any{
				"base_url": "https://api.example.com/v1",
				"api_key":  "sk-test",
				"model":    "vision-chat",
			},
		},
		Tts: config.TtsConfig{Provider: "off"},
	}
	sess, err := Start(t.Context(), staticConfigProvider{cfg: cfg}, transport.LocalTransport{
		OnEvent: func(e transport.Event) error {
			if e.Kind == transport.ResponseDone {
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
			return nil
		},
	}, Options{MCP: mcpClient})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()
	sess.chatSession.client.HTTPClient = &http.Client{Transport: rt}

	if err := sess.SendText(t.Context(), "看看我的屏幕", true); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ResponseDone")
	}

	reqMu.Lock()
	body := secondRoundBody
	reqMu.Unlock()
	if !strings.Contains(body, `"role":"tool"`) || !strings.Contains(body, `"image_url"`) || !strings.Contains(body, "data:image/jpeg;base64,"+b64) {
		t.Fatalf("second round request did not attach screenshot image: %s", body)
	}
	// Privacy: screenshot must NOT be persisted in chat history messages.
	sess.chatSession.mu.Lock()
	histJSON, _ := json.Marshal(sess.chatSession.messages)
	sess.chatSession.mu.Unlock()
	if strings.Contains(string(histJSON), "data:image/jpeg;base64,") {
		t.Fatalf("screenshot must not persist in chat history: %s", string(histJSON))
	}
}
