package session

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

type staticConfigProvider struct{ cfg config.UConfig }

func (s staticConfigProvider) GetUserConfigWithContext(context.Context, config.UserConfigRequest) (config.UConfig, error) {
	return s.cfg, nil
}

type chatRTFunc func(*http.Request) (*http.Response, error)

func (f chatRTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatCompletionsSessionToolCallAndPureTextWarning(t *testing.T) {
	reg := mcp.NewRegistry()
	called := false
	reg.Register(mcp.Tool{
		Name:        "self.test.ping",
		Description: "test ping tool",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`),
	}, nil, func(_ context.Context, args json.RawMessage) (mcp.CallToolResult, error) {
		called = true
		return mcp.NewTextResult("pong:"+string(args), false), nil
	})
	mcpSrv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	mcpClient := mcp.NewClient(mcpSrv)
	defer mcpClient.Close()

	var round int
	var reqMu sync.Mutex
	rt := chatRTFunc(func(r *http.Request) (*http.Response, error) {
		reqMu.Lock()
		round++
		cur := round
		reqMu.Unlock()
		if cur == 1 {
			sse := strings.Join([]string{
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"self_test_ping","arguments":"{\"msg\":\"hi\"}"}}]},"finish_reason":"tool_calls"}]}`,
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
			`data: {"choices":[{"delta":{"content":"收到啦，"}}]}`,
			`data: {"choices":[{"delta":{"content":"工具返回正常！"},"finish_reason":"stop"}]}`,
			`data: [DONE]`,
			``,
		}, "\n")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})

	var evMu sync.Mutex
	var events []transport.Event
	doneCh := make(chan struct{}, 2)

	cfg := config.UConfig{
		SystemPrompt: "你是红莉栖。",
		Llm: config.LlmConfig{
			Provider: "openai_chat",
			Model:    "deepseek-chat",
			Config: map[string]any{
				"base_url": "https://api.example.com/v1",
				"api_key":  "sk-test",
				"model":    "deepseek-chat",
			},
		},
		Tts: config.TtsConfig{Provider: "off"},
	}

	sess, err := Start(t.Context(), staticConfigProvider{cfg: cfg}, transport.LocalTransport{
		OnEvent: func(e transport.Event) error {
			evMu.Lock()
			events = append(events, e)
			evMu.Unlock()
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
		t.Fatalf("Start chat session: %v", err)
	}
	defer sess.Close()
	sess.chatSession.client.HTTPClient = &http.Client{Transport: rt}

	if err := sess.SendText(t.Context(), "帮我 ping 一下", true); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ResponseDone")
	}

	if !called {
		t.Fatal("expected MCP tool self.test.ping to be called")
	}

	// Audio input without STT must emit a friendly ServerError once.
	_ = sess.AppendAudio(make([]byte, 320))
	_ = sess.AppendAudio(make([]byte, 320))

	evMu.Lock()
	var sentences []string
	var serverErrors int
	for _, e := range events {
		if e.Kind == transport.SentenceStart {
			sentences = append(sentences, e.Text)
		}
		if e.Kind == transport.ServerError {
			serverErrors++
		}
	}
	evMu.Unlock()

	if got := strings.Join(sentences, ""); !strings.Contains(got, "工具返回正常") {
		t.Fatalf("unexpected sentences: %v", sentences)
	}
	if serverErrors != 1 {
		t.Fatalf("expected exactly 1 friendly voice-input warning, got %d", serverErrors)
	}
}
