package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

type fakeScreenBackend struct {
	res      ScreenCaptureResult
	err      error
	lastArgs ScreenCaptureParams
	calls    int
}

func (f *fakeScreenBackend) CaptureScreen(_ context.Context, in ScreenCaptureParams) (ScreenCaptureResult, error) {
	f.calls++
	f.lastArgs = in
	if f.err != nil {
		return ScreenCaptureResult{}, f.err
	}
	return f.res, nil
}

func TestRegisterScreenToolsGatingAndImageResult(t *testing.T) {
	var enabled atomic.Bool
	enabled.Store(false)

	backend := &fakeScreenBackend{
		res: ScreenCaptureResult{
			ImageBase64: "/9j/4AAQSkZJRg==",
			MIME:        "image/jpeg",
			Width:       1280,
			Height:      720,
			Bytes:       12345,
			CapturedAt:  "2026-12-29T12:00:00Z",
			Display:     "main",
		},
	}

	reg := NewRegistry()
	RegisterScreenTools(reg, backend, enabled.Load)
	srv := NewServer(ServerOptions{Registry: reg})
	client := NewClient(srv)
	defer client.Close()

	if err := client.Initialize(t.Context()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	// Disabled by default: hidden from tools/list and rejected by tools/call with -32602.
	tools, err := client.ListTools(t.Context())
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 0 {
		t.Fatalf("expected 0 visible tools while disabled, got %+v", tools)
	}
	if _, err := client.CallTool(t.Context(), "self.screen.capture", json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "-32602") {
		t.Fatalf("calling gated screen tool must fail with -32602, got %v", err)
	}
	if backend.calls != 0 {
		t.Fatalf("backend must not be invoked while gated off: calls=%d", backend.calls)
	}

	// Turn gate on -> visible and returns text summary + image content block.
	enabled.Store(true)
	reg.Refresh()

	tools, err = client.ListTools(t.Context())
	if err != nil {
		t.Fatalf("ListTools after enable: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "self.screen.capture" {
		t.Fatalf("unexpected tools after enable: %+v", tools)
	}

	res, err := client.CallTool(t.Context(), "self.screen.capture", json.RawMessage(`{"question":"看看报错","max_width":960}`))
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %+v", res)
	}
	if backend.lastArgs.Question != "看看报错" || backend.lastArgs.MaxWidth != 960 {
		t.Fatalf("unexpected backend args: %+v", backend.lastArgs)
	}

	text := ResultText(res)
	if !strings.Contains(text, `"ok":true`) || !strings.Contains(text, `"includedInContext":true`) || !strings.Contains(text, `"width":1280`) {
		t.Fatalf("unexpected text summary: %s", text)
	}
	imgs := ResultImages(res)
	if len(imgs) != 1 || imgs[0].MIMEType != "image/jpeg" || imgs[0].Data != "/9j/4AAQSkZJRg==" {
		t.Fatalf("unexpected image content blocks: %+v", imgs)
	}

	// Backend error -> isError=true, no image blocks.
	backend.err = errors.New("screen recording denied")
	errRes, err := client.CallTool(t.Context(), "self.screen.capture", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool backend error should return tool error result, not RPC error: %v", err)
	}
	if !errRes.IsError || !strings.Contains(ResultText(errRes), "denied") || len(ResultImages(errRes)) != 0 {
		t.Fatalf("unexpected backend error result: %+v", errRes)
	}

	// Invalid max_width -> isError=true without hitting backend.
	prevCalls := backend.calls
	badArgs, err := client.CallTool(t.Context(), "self.screen.capture", json.RawMessage(`{"max_width":50}`))
	if err != nil || !badArgs.IsError || backend.calls != prevCalls {
		t.Fatalf("invalid max_width = (%+v, %v) calls=%d", badArgs, err, backend.calls)
	}
}

func TestRegisterScreenToolsUnsupportedGatePanics(t *testing.T) {
	type namedGate func() bool
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("unsupported gate type must panic instead of failing open")
		}
	}()
	RegisterScreenTools(NewRegistry(), &fakeScreenBackend{}, namedGate(func() bool { return false }))
}
