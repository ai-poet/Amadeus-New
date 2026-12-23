package omni

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxConcurrentTools  = 8
	DefaultToolTimeout  = 30 * time.Second
	MaxToolOutputBytes  = 8 << 10
	toolOutputTruncated = "truncated"
)

// ToolSuppressContinueError 允许 ToolExecutor 回传 Output 以闭合 Realtime 的 function_call，
// 但指示 ToolBridge 跳过该 response 结束后的 ContinueResponse（用于退出对话、切歌静默、直接 TTS 或媒体播放）。
type ToolSuppressContinueError struct {
	Output string
}

func (e *ToolSuppressContinueError) Error() string {
	return "omni: tool suppressed continuation"
}

// ToolExecutor 复用调用方已有的工具表与执行路径。
type ToolExecutor func(ctx context.Context, name, arguments string) (string, error)

// ToolBridgeConfig 定义 Realtime 工具结果回传与续答动作。
type ToolBridgeConfig struct {
	BaseContext      context.Context
	Execute          ToolExecutor
	SendOutput       func(ctx context.Context, callID, output string) error
	ContinueResponse func(context.Context) error
	Timeout          time.Duration
	OnActivity       func()
	OnError          func(error)
	// OnDrained 在最后一批工具调用完成清理（含 suppressContinue 路径）且无在途响应时调用。
	OnDrained func()
}

type toolCallState struct {
	callID           string
	output           string
	complete         bool
	suppressContinue bool
}

type toolResponseState struct {
	responseID string
	ctx        context.Context
	cancel     context.CancelFunc
	calls      []*toolCallState
	callIDs    map[string]struct{}
	done       bool
	cancelled  bool
	flushing   bool
}

// ToolBridge 串行回传同一 response 的工具结果，且只在 response.done 后续答。
type ToolBridge struct {
	execute          ToolExecutor
	sendOutput       func(ctx context.Context, callID, output string) error
	continueResponse func(context.Context) error
	timeout          time.Duration
	onActivity       func()
	onError          func(error)
	onDrained        func()

	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	slots     chan struct{}
	responses map[string]*toolResponseState
}

func NewToolBridge(config ToolBridgeConfig) *ToolBridge {
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = DefaultToolTimeout
	}
	baseCtx := config.BaseContext
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(baseCtx)
	return &ToolBridge{
		execute:          config.Execute,
		sendOutput:       config.SendOutput,
		continueResponse: config.ContinueResponse,
		timeout:          timeout,
		onActivity:       config.OnActivity,
		onError:          config.OnError,
		onDrained:        config.OnDrained,
		ctx:              ctx,
		cancel:           cancel,
		slots:            make(chan struct{}, maxConcurrentTools),
		responses:        make(map[string]*toolResponseState),
	}
}

func (b *ToolBridge) HandleFunctionCall(event *FunctionCallArgumentsDoneEvent) {
	b.HandleFunctionCallWithContext(event, nil)
}

// HandleFunctionCallWithContext 让工具执行和续答继承该轮选项，取消仍由工具桥控制。
func (b *ToolBridge) HandleFunctionCallWithContext(event *FunctionCallArgumentsDoneEvent, decorate func(context.Context) context.Context) {
	if b == nil || event == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	response := b.responses[event.ResponseID]
	if response == nil {
		response = &toolResponseState{
			responseID: event.ResponseID,
			callIDs:    make(map[string]struct{}),
		}
		parent := b.ctx
		if decorate != nil {
			parent = decorate(parent)
		}
		response.ctx, response.cancel = context.WithCancel(parent)
		b.responses[event.ResponseID] = response
	}
	if response.done || response.cancelled || response.flushing {
		b.mu.Unlock()
		return
	}
	if _, duplicate := response.callIDs[event.CallID]; duplicate {
		b.mu.Unlock()
		return
	}
	response.callIDs[event.CallID] = struct{}{}
	call := &toolCallState{callID: event.CallID}
	response.calls = append(response.calls, call)
	select {
	case b.slots <- struct{}{}:
	default:
		call.output = `{"error":"tool capacity exceeded"}`
		call.complete = true
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()

	go b.executeCall(response, call, event.Name, event.Arguments)
}

func (b *ToolBridge) HandleResponseDone(event *ResponseEvent) {
	if b == nil || event == nil {
		return
	}
	b.mu.Lock()
	response := b.responses[event.Response.ID]
	if response == nil {
		b.mu.Unlock()
		return
	}
	response.done = true
	switch strings.ToLower(event.Response.Status) {
	case "cancelled", "failed", "incomplete":
		response.cancelled = true
		response.cancel()
		delete(b.responses, event.Response.ID)
	}
	b.mu.Unlock()
	b.flushIfReady(response)
}

// HasPending 返回当前是否仍有未完成回传或续答的工具调用响应。
func (b *ToolBridge) HasPending() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hasPendingLocked()
}

func (b *ToolBridge) hasPendingLocked() bool {
	if b.closed {
		return false
	}
	for _, response := range b.responses {
		if response != nil && !response.cancelled {
			return true
		}
	}
	return false
}

// Cancel 取消指定 response 的续答；同时取消对应工具的执行上下文。
func (b *ToolBridge) Cancel(responseID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if response := b.responses[responseID]; response != nil {
		response.cancelled = true
		response.cancel()
		delete(b.responses, responseID)
	}
	b.mu.Unlock()
}

func (b *ToolBridge) CancelAll() {
	if b == nil {
		return
	}
	b.mu.Lock()
	for _, response := range b.responses {
		response.cancelled = true
		response.cancel()
	}
	b.responses = make(map[string]*toolResponseState)
	b.mu.Unlock()
}

func (b *ToolBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.responses = make(map[string]*toolResponseState)
	b.cancel()
	b.mu.Unlock()
}

func (b *ToolBridge) executeCall(response *toolResponseState, call *toolCallState, name, arguments string) {
	ctx, cancel := context.WithTimeout(response.ctx, b.timeout)
	defer cancel()
	activityDone := make(chan struct{})
	defer close(activityDone)
	if b.onActivity != nil {
		b.onActivity()
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					b.onActivity()
				case <-activityDone:
					return
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	output := ""
	suppressContinue := false
	if b.execute == nil {
		<-b.slots
		output = toolErrorOutput(errors.New("tool executor is not configured"))
	} else {
		type executionResult struct {
			output string
			err    error
		}
		resultCh := make(chan executionResult, 1)
		go func() {
			defer func() { <-b.slots }()
			result, err := b.execute(ctx, name, arguments)
			resultCh <- executionResult{output: result, err: err}
		}()
		select {
		case result := <-resultCh:
			var suppressErr *ToolSuppressContinueError
			if errors.As(result.err, &suppressErr) {
				output = truncateToolOutput(suppressErr.Output)
				suppressContinue = true
			} else if result.err != nil {
				output = toolErrorOutput(result.err)
			} else {
				output = truncateToolOutput(result.output)
			}
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				output = `{"error":"timeout"}`
			} else {
				output = toolErrorOutput(ctx.Err())
			}
		}
	}

	b.mu.Lock()
	call.output = output
	call.suppressContinue = suppressContinue
	call.complete = true
	b.mu.Unlock()
	b.flushIfReady(response)
}

func (b *ToolBridge) flushIfReady(response *toolResponseState) {
	b.mu.Lock()
	if b.closed || response.cancelled || response.flushing || !response.done || len(response.calls) == 0 {
		b.mu.Unlock()
		return
	}
	for _, call := range response.calls {
		if !call.complete {
			b.mu.Unlock()
			return
		}
	}
	response.flushing = true
	defer func() {
		b.mu.Lock()
		if b.responses[response.responseID] == response {
			delete(b.responses, response.responseID)
		}
		response.cancel()
		drained := !b.closed && !b.hasPendingLocked()
		onDrained := b.onDrained
		b.mu.Unlock()
		if drained && onDrained != nil {
			onDrained()
		}
	}()
	calls := append([]*toolCallState(nil), response.calls...)
	b.mu.Unlock()

	suppressContinue := false
	for _, call := range calls {
		if call.suppressContinue {
			suppressContinue = true
		}
		if response.ctx.Err() != nil {
			return
		}
		if b.sendOutput == nil {
			b.reportError(errors.New("omni: 工具结果回传未配置"))
			return
		}
		if err := b.sendOutput(response.ctx, call.callID, call.output); err != nil {
			if response.ctx.Err() != nil {
				return
			}
			b.reportError(err)
			return
		}
	}
	if suppressContinue || response.ctx.Err() != nil {
		return
	}
	if b.continueResponse == nil {
		b.reportError(errors.New("omni: 工具续答未配置"))
		return
	}
	if err := b.continueResponse(response.ctx); err != nil && response.ctx.Err() == nil {
		b.reportError(err)
	}
}

func (b *ToolBridge) reportError(err error) {
	if b.onError != nil {
		b.onError(err)
	}
}

func toolErrorOutput(err error) string {
	payload, marshalErr := json.Marshal(map[string]string{"error": err.Error()})
	if marshalErr != nil {
		return `{"error":"tool execution failed"}`
	}
	return string(payload)
}

func truncateToolOutput(output string) string {
	if len(output) <= MaxToolOutputBytes {
		return output
	}
	prefix := output[:MaxToolOutputBytes]
	for !utf8.ValidString(prefix) {
		prefix = prefix[:len(prefix)-1]
	}
	payload, err := json.Marshal(map[string]any{
		"output":            prefix,
		toolOutputTruncated: true,
	})
	if err != nil {
		return `{"error":"failed to encode truncated tool output","truncated":true}`
	}
	return string(payload)
}
