package openaichat

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNormalizeBaseURL(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com/v1/":                 "https://api.deepseek.com/v1",
		"https://api.deepseek.com/v1/chat/completions": "https://api.deepseek.com/v1",
		"http://127.0.0.1:11434/v1":                    "http://127.0.0.1:11434/v1",
	}
	for in, want := range cases {
		if got := NormalizeBaseURL(in); got != want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChatStreamTextThinkFilterAndToolCalls(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"<thi"}}]}`,
		`data: {"choices":[{"delta":{"content":"nk>内部推理</thi"}}]}`,
		`data: {"choices":[{"delta":{"content":"nk>你好，"}}]}`,
		`data: {"choices":[{"delta":{"content":"冈部！"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"self_reminder_create","arguments":"{\"body\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"喝水\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
		``,
	}, "\n")

	var gotAuth, gotExtra, gotURL string
	var gotBody map[string]any

	client := Client{
		BaseURL:      "https://api.example.com/v1/chat/completions",
		APIKey:       "sk-test-123",
		Model:        "deepseek-chat",
		ExtraHeaders: map[string]string{"HTTP-Referer": "https://amadeus.local"},
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				gotURL = r.URL.String()
				gotAuth = r.Header.Get("Authorization")
				gotExtra = r.Header.Get("HTTP-Referer")
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &gotBody)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
				}, nil
			}),
		},
	}

	var deltas []string
	res, err := client.ChatStream(t.Context(), StreamRequest{
		Messages: []Message{
			{
				Role: "user",
				Content: []ContentPart{
					{Type: "text", Text: "看图"},
					{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/jpeg;base64,AAAA"}},
				},
			},
		},
	}, func(d string) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if gotURL != "https://api.example.com/v1/chat/completions" {
		t.Fatalf("URL = %q", gotURL)
	}
	if gotAuth != "Bearer sk-test-123" || gotExtra != "https://amadeus.local" {
		t.Fatalf("headers auth=%q extra=%q", gotAuth, gotExtra)
	}
	if res.Text != "你好，冈部！" || strings.Join(deltas, "") != "你好，冈部！" {
		t.Fatalf("text = %q, deltas = %v (think tags should be stripped)", res.Text, deltas)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].ID != "call_1" ||
		res.ToolCalls[0].Function.Name != "self_reminder_create" ||
		res.ToolCalls[0].Function.Arguments != `{"body":"喝水"}` {
		t.Fatalf("unexpected toolCalls: %+v", res.ToolCalls)
	}
}

func TestProbeModelsAndFallback(t *testing.T) {
	t.Run("models list succeeds", func(t *testing.T) {
		client := Client{
			BaseURL: "https://api.example.com/v1",
			APIKey:  "sk-ok",
			Model:   "gpt-4o",
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"gpt-4o"},{"id":"deepseek-chat"}]}`)),
						}, nil
					}
					return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}),
			},
		}
		res, err := client.Probe(t.Context())
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if res.Method != "models" || len(res.Models) != 2 || res.Models[0] != "deepseek-chat" {
			t.Fatalf("unexpected probe result: %+v", res)
		}
	})

	t.Run("401 redacts API key and fails immediately", func(t *testing.T) {
		client := Client{
			BaseURL: "https://api.example.com/v1",
			APIKey:  "sk-super-secret",
			Model:   "gpt-4o",
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"invalid key sk-super-secret"}}`)),
					}, nil
				}),
			},
		}
		_, err := client.Probe(t.Context())
		if err == nil {
			t.Fatal("expected 401 error")
		}
		if strings.Contains(err.Error(), "sk-super-secret") {
			t.Fatalf("API error leaked key: %v", err)
		}
	})
}
