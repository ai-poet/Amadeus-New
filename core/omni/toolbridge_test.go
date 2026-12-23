package omni

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type toolBridgeRecording struct {
	mu         sync.Mutex
	outputs    map[string]string
	continued  int
	outputCh   chan struct{}
	continueCh chan struct{}
}

func newToolBridgeRecording() *toolBridgeRecording {
	return &toolBridgeRecording{
		outputs:    make(map[string]string),
		outputCh:   make(chan struct{}, 8),
		continueCh: make(chan struct{}, 1),
	}
}

func (r *toolBridgeRecording) config(execute ToolExecutor) ToolBridgeConfig {
	return ToolBridgeConfig{
		Execute: execute,
		SendOutput: func(ctx context.Context, callID, output string) error {
			r.mu.Lock()
			r.outputs[callID] = output
			r.mu.Unlock()
			r.outputCh <- struct{}{}
			return nil
		},
		ContinueResponse: func(context.Context) error {
			r.mu.Lock()
			r.continued++
			r.mu.Unlock()
			r.continueCh <- struct{}{}
			return nil
		},
		Timeout: 30 * time.Millisecond,
	}
}

func waitToolContinuation(t *testing.T, recording *toolBridgeRecording) {
	t.Helper()
	select {
	case <-recording.continueCh:
	case <-time.After(time.Second):
		t.Fatal("工具结果后未续答")
	}
}

func TestToolBridgeSuccessReturnsOutputThenContinues(t *testing.T) {
	recording := newToolBridgeRecording()
	var order []string
	var mu sync.Mutex
	config := recording.config(func(_ context.Context, name, arguments string) (string, error) {
		if name != "get_weather" || arguments != `{"city":"上海"}` {
			t.Fatalf("工具调用参数 = %s %s", name, arguments)
		}
		return `{"temperature":26}`, nil
	})
	config.SendOutput = func(ctx context.Context, callID, output string) error {
		mu.Lock()
		order = append(order, "output:"+callID)
		mu.Unlock()
		return recording.config(nil).SendOutput(ctx, callID, output)
	}
	config.ContinueResponse = func(ctx context.Context) error {
		mu.Lock()
		order = append(order, "continue")
		mu.Unlock()
		return recording.config(nil).ContinueResponse(ctx)
	}
	bridge := NewToolBridge(config)
	defer bridge.Close()
	bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{
		ResponseID: "resp_tool", CallID: "call_weather", Name: "get_weather", Arguments: `{"city":"上海"}`,
	})
	bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_tool", Status: "completed"}})
	waitToolContinuation(t, recording)

	mu.Lock()
	if len(order) != 2 || order[0] != "output:call_weather" || order[1] != "continue" {
		t.Fatalf("工具回传顺序 = %v", order)
	}
	mu.Unlock()
	recording.mu.Lock()
	defer recording.mu.Unlock()
	if recording.outputs["call_weather"] != `{"temperature":26}` {
		t.Fatalf("工具 output = %q", recording.outputs["call_weather"])
	}
}

func TestToolBridgeTimeoutReturnsFailureAndDoesNotBlock(t *testing.T) {
	recording := newToolBridgeRecording()
	config := recording.config(func(ctx context.Context, _, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	config.Timeout = 20 * time.Millisecond
	bridge := NewToolBridge(config)
	defer bridge.Close()
	started := time.Now()
	bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{ResponseID: "resp_timeout", CallID: "call_timeout", Name: "slow"})
	bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_timeout", Status: "completed"}})
	waitToolContinuation(t, recording)
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("工具超时阻塞了 %s", elapsed)
	}
	recording.mu.Lock()
	defer recording.mu.Unlock()
	if got := recording.outputs["call_timeout"]; got != `{"error":"timeout"}` {
		t.Fatalf("超时 output = %q", got)
	}
}

func TestToolBridgeTruncatesOutputAt8KB(t *testing.T) {
	recording := newToolBridgeRecording()
	bridge := NewToolBridge(recording.config(func(context.Context, string, string) (string, error) {
		return strings.Repeat("a", MaxToolOutputBytes+100), nil
	}))
	defer bridge.Close()
	bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{ResponseID: "resp_large", CallID: "call_large", Name: "large"})
	bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_large", Status: "completed"}})
	waitToolContinuation(t, recording)
	recording.mu.Lock()
	defer recording.mu.Unlock()
	var output struct {
		Output    string `json:"output"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(recording.outputs["call_large"]), &output); err != nil {
		t.Fatalf("截断结果不是 JSON: %v", err)
	}
	if !output.Truncated || len(output.Output) != MaxToolOutputBytes {
		t.Fatalf("截断结果长度 = %d, truncated = %v", len(output.Output), output.Truncated)
	}
}

func TestToolBridgeUnknownToolReturnsErrorAndContinues(t *testing.T) {
	recording := newToolBridgeRecording()
	bridge := NewToolBridge(recording.config(func(context.Context, string, string) (string, error) {
		return "", errors.New("tool not found")
	}))
	defer bridge.Close()
	bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{ResponseID: "resp_unknown", CallID: "call_unknown", Name: "missing"})
	bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_unknown", Status: "completed"}})
	waitToolContinuation(t, recording)
	recording.mu.Lock()
	defer recording.mu.Unlock()
	var output map[string]string
	if err := json.Unmarshal([]byte(recording.outputs["call_unknown"]), &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output["error"], "tool not found") || recording.continued != 1 {
		t.Fatalf("未知工具结果 = %+v, continued = %d", output, recording.continued)
	}
}

func TestToolBridgeDoesNotContinueBeforeResponseDone(t *testing.T) {
	recording := newToolBridgeRecording()
	bridge := NewToolBridge(recording.config(func(context.Context, string, string) (string, error) {
		return "ok", nil
	}))
	defer bridge.Close()
	bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{ResponseID: "resp_wait", CallID: "call_wait", Name: "tool"})
	select {
	case <-recording.continueCh:
		t.Fatal("response.done 前不应续答")
	case <-time.After(50 * time.Millisecond):
	}
	bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_wait", Status: "completed"}})
	waitToolContinuation(t, recording)
}

func TestToolBridgeInterruptCancelsExecutionAndFlush(t *testing.T) {
	for _, duringFlush := range []bool{false, true} {
		entered, exited := make(chan struct{}), make(chan struct{})
		r := newToolBridgeRecording()
		config := r.config(func(ctx context.Context, _, _ string) (string, error) {
			if !duringFlush {
				close(entered)
				<-ctx.Done()
				close(exited)
			}
			return "ok", nil
		})
		config.Timeout = time.Minute
		if duringFlush {
			config.SendOutput = func(ctx context.Context, _, _ string) error {
				close(entered)
				<-ctx.Done()
				close(exited)
				return ctx.Err()
			}
		}
		b := NewToolBridge(config)
		b.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{ResponseID: "r", CallID: "c"})
		done := make(chan struct{})
		go func() {
			b.HandleResponseDone(&ResponseEvent{Response: Response{ID: "r", Status: "completed"}})
			close(done)
		}()
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("barrier")
		}
		b.CancelAll()
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Fatal("tool not cancelled")
		}
		<-done
		select {
		case <-r.continueCh:
			t.Fatal("cancelled response continued")
		default:
		}
		b.Close()
	}
}

func TestP0_10ToolBridgeBaseContextTimeoutAndSuppressContinue(t *testing.T) {
	if DefaultToolTimeout != 30*time.Second {
		t.Fatalf("DefaultToolTimeout = %v, want 30s", DefaultToolTimeout)
	}

	type ctxKey string
	const opKey ctxKey = "chat_session_operator"
	baseCtx := context.WithValue(context.Background(), opKey, "operator-instance")

	recording := newToolBridgeRecording()
	gotOp := ""
	cfg := recording.config(func(ctx context.Context, name, _ string) (string, error) {
		if v, ok := ctx.Value(opKey).(string); ok {
			gotOp = v
		}
		return "", &ToolSuppressContinueError{Output: "已切换下一首"}
	})
	cfg.BaseContext = baseCtx
	cfg.Timeout = 0 // 触发默认 30s 超时

	bridge := NewToolBridge(cfg)
	defer bridge.Close()
	if bridge.timeout != 30*time.Second {
		t.Fatalf("bridge.timeout = %v, want 30s", bridge.timeout)
	}

	bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{
		ResponseID: "resp_sup", CallID: "call_music", Name: "control_music_playback", Arguments: `{"action":"next"}`,
	})
	bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_sup", Status: "completed"}})

	select {
	case <-recording.outputCh:
	case <-time.After(time.Second):
		t.Fatal("未收到工具 output 回传")
	}

	select {
	case <-recording.continueCh:
		t.Fatal("ToolSuppressContinueError 不应触发 ContinueResponse")
	case <-time.After(80 * time.Millisecond):
	}

	if gotOp != "operator-instance" {
		t.Fatalf("BaseContext 未透传到工具执行 ctx: got=%q", gotOp)
	}
	recording.mu.Lock()
	defer recording.mu.Unlock()
	if recording.outputs["call_music"] != "已切换下一首" {
		t.Fatalf("output = %q, want %q", recording.outputs["call_music"], "已切换下一首")
	}
}

func TestToolBridgeHasPendingAndOnDrained(t *testing.T) {
	for _, suppress := range []bool{false, true} {
		name := "continue"
		if suppress {
			name = "suppress_continue"
		}
		t.Run(name, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			drainedCh := make(chan struct{}, 2)

			recording := newToolBridgeRecording()
			cfg := recording.config(func(context.Context, string, string) (string, error) {
				close(entered)
				<-release
				if suppress {
					return "", &ToolSuppressContinueError{Output: "已静默执行"}
				}
				return `{"ok":true}`, nil
			})
			cfg.Timeout = time.Second
			cfg.OnDrained = func() {
				drainedCh <- struct{}{}
			}
			bridge := NewToolBridge(cfg)
			defer bridge.Close()

			if bridge.HasPending() {
				t.Fatal("初始状态 HasPending 应为 false")
			}
			bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{
				ResponseID: "resp_1", CallID: "call_1", Name: "slow_tool", Arguments: `{}`,
			})
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("工具未进入执行")
			}
			if !bridge.HasPending() {
				t.Fatal("工具执行中 HasPending 应为 true")
			}
			bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_1", Status: "completed"}})
			if !bridge.HasPending() {
				t.Fatal("response.done 后工具尚未完成，HasPending 应仍为 true")
			}
			select {
			case <-drainedCh:
				t.Fatal("工具完成前不应触发 OnDrained")
			case <-time.After(50 * time.Millisecond):
			}

			unblock()
			select {
			case <-recording.outputCh:
			case <-time.After(time.Second):
				t.Fatal("未收到工具 output")
			}
			if !suppress {
				waitToolContinuation(t, recording)
			}
			select {
			case <-drainedCh:
			case <-time.After(time.Second):
				t.Fatal("工具收尾后未触发 OnDrained")
			}
			if bridge.HasPending() {
				t.Fatal("工具全部收尾后 HasPending 应为 false")
			}
		})
	}
}

func TestToolBridgeCancelAllAfterResponseDoneSkipsOutputAndContinue(t *testing.T) {
	entered := make(chan struct{})
	cancelled := make(chan struct{})
	recording := newToolBridgeRecording()
	cfg := recording.config(func(ctx context.Context, _, _ string) (string, error) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		return "", ctx.Err()
	})
	cfg.Timeout = 5 * time.Second
	bridge := NewToolBridge(cfg)
	defer bridge.Close()

	bridge.HandleFunctionCall(&FunctionCallArgumentsDoneEvent{
		ResponseID: "resp_slow", CallID: "call_slow", Name: "self_camera_take_photo", Arguments: `{}`,
	})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("工具未进入执行")
	}
	bridge.HandleResponseDone(&ResponseEvent{Response: Response{ID: "resp_slow", Status: "completed"}})
	if !bridge.HasPending() {
		t.Fatal("response.done 后阻塞工具应保持 pending")
	}

	bridge.CancelAll()
	if bridge.HasPending() {
		t.Fatal("CancelAll 后 HasPending 应立即为 false")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("CancelAll 未取消在途工具上下文")
	}
	select {
	case <-recording.outputCh:
		t.Fatal("CancelAll 后不应发送 function_call_output")
	case <-recording.continueCh:
		t.Fatal("CancelAll 后不应触发 ContinueResponse")
	case <-time.After(80 * time.Millisecond):
	}
}
