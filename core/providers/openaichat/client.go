// Package openaichat implements a zero-dependency OpenAI Chat Completions
// streaming SSE client (compatible with OpenAI, DeepSeek, OpenRouter,
// SiliconFlow, Ollama, LM Studio, OneAPI/NewAPI) plus optional Whisper STT.
package openaichat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Client talks to any OpenAI-compatible Chat Completions endpoint.
type Client struct {
	BaseURL      string
	APIKey       string
	Model        string
	ExtraHeaders map[string]string
	HTTPClient   *http.Client
}

// ContentPart represents one multimodal content item in a user message.
type ContentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

// ImageURL carries a data URL or image link for vision-capable models.
type ImageURL struct {
	URL string `json:"url"`
}

// ToolCall represents a model-requested function invocation.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolFunction names the function and holds its JSON arguments.
type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Message is one chat message. Content may be a string or []ContentPart.
type Message struct {
	Role       string     `json:"role"`
	Content    any        `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// ToolDef declares a callable function in OpenAI tools format.
type ToolDef struct {
	Type     string          `json:"type"`
	Function ToolFunctionDef `json:"function"`
}

// ToolFunctionDef describes a tool's name, summary, and JSON schema.
type ToolFunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// StreamRequest specifies parameters for ChatStream.
type StreamRequest struct {
	Model     string
	Messages  []Message
	Tools     []ToolDef
	MaxTokens int
}

// StreamResult is returned after a streaming completion finishes.
type StreamResult struct {
	Text         string
	ToolCalls    []ToolCall
	FinishReason string
}

// ProbeResult describes the outcome of testing connectivity to a chat endpoint.
type ProbeResult struct {
	LatencyMS int64    `json:"latencyMs"`
	Models    []string `json:"models,omitempty"`
	Method    string   `json:"method"`
}

// NormalizeBaseURL trims trailing slashes and strips a trailing
// /chat/completions suffix if the user pasted the full endpoint URL.
func NormalizeBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, "/")
	lower := strings.ToLower(s)
	if strings.HasSuffix(lower, "/chat/completions") {
		s = s[:len(s)-len("/chat/completions")]
		s = strings.TrimRight(s, "/")
	}
	return s
}

func (c Client) chatCompletionsURL() string {
	base := NormalizeBaseURL(c.BaseURL)
	return base + "/chat/completions"
}

func (c Client) modelsURL() string {
	base := NormalizeBaseURL(c.BaseURL)
	return base + "/models"
}

func (c Client) httpClient(timeout time.Duration) *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: timeout}
}

func (c Client) applyHeaders(req *http.Request) {
	if key := strings.TrimSpace(c.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range c.ExtraHeaders {
		if kt := strings.TrimSpace(k); kt != "" {
			req.Header.Set(kt, strings.TrimSpace(v))
		}
	}
}

// ChatStream sends a streaming Chat Completions request, delivering visible
// text deltas (with <think>...</think> reasoning tags stripped) to onDelta and
// assembling incremental tool_calls across SSE chunks.
func (c Client) ChatStream(ctx context.Context, req StreamRequest, onDelta func(string) error) (StreamResult, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(c.Model)
	}
	if model == "" {
		return StreamResult{}, errors.New("openaichat: model is required")
	}
	endpoint := c.chatCompletionsURL()
	if endpoint == "/chat/completions" {
		return StreamResult{}, errors.New("openaichat: base URL is required")
	}

	payload := map[string]any{
		"model":    model,
		"messages": req.Messages,
		"stream":   true,
	}
	if len(req.Tools) > 0 {
		payload["tools"] = req.Tools
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return StreamResult{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return StreamResult{}, fmt.Errorf("openaichat: invalid URL: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	c.applyHeaders(httpReq)

	// Streaming requests should rely on ctx cancellation rather than a short fixed timeout.
	resp, err := c.httpClient(0).Do(httpReq)
	if err != nil {
		return StreamResult{}, fmt.Errorf("openaichat: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return StreamResult{}, formatAPIError(resp.StatusCode, resp.Body, c.APIKey)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		return c.parseNonStreamingResponse(resp.Body, onDelta)
	}

	return parseSSEStream(resp.Body, onDelta)
}

func (c Client) parseNonStreamingResponse(r io.Reader, onDelta func(string) error) (StreamResult, error) {
	var body struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   string     `json:"content"`
				ToolCalls []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&body); err != nil {
		return StreamResult{}, fmt.Errorf("openaichat: decode response: %w", err)
	}
	if len(body.Choices) == 0 {
		return StreamResult{}, nil
	}
	choice := body.Choices[0]
	var filter thinkFilter
	visible := filter.Push(choice.Message.Content) + filter.Flush()
	if visible != "" && onDelta != nil {
		if err := onDelta(visible); err != nil {
			return StreamResult{}, err
		}
	}
	return StreamResult{
		Text:         visible,
		ToolCalls:    choice.Message.ToolCalls,
		FinishReason: choice.FinishReason,
	}, nil
}

type sseChunk struct {
	Choices []struct {
		FinishReason *string `json:"finish_reason"`
		Delta        struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
	} `json:"error"`
}

func parseSSEStream(r io.Reader, onDelta func(string) error) (StreamResult, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var (
		fullText     strings.Builder
		filter       thinkFilter
		finishReason string
		toolMap      = make(map[int]*ToolCall)
		toolOrder    []int
	)

	emit := func(text string) error {
		if text == "" {
			return nil
		}
		fullText.WriteString(text)
		if onDelta != nil {
			return onDelta(text)
		}
		return nil
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}

		var chunk sseChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil && strings.TrimSpace(chunk.Error.Message) != "" {
			return StreamResult{}, fmt.Errorf("openaichat: upstream error: %s", strings.TrimSpace(chunk.Error.Message))
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			finishReason = *choice.FinishReason
		}
		if choice.Delta.Content != "" {
			if out := filter.Push(choice.Delta.Content); out != "" {
				if err := emit(out); err != nil {
					return StreamResult{}, err
				}
			}
		}
		for _, tc := range choice.Delta.ToolCalls {
			entry, ok := toolMap[tc.Index]
			if !ok {
				entry = &ToolCall{Type: "function"}
				toolMap[tc.Index] = entry
				toolOrder = append(toolOrder, tc.Index)
			}
			if tc.ID != "" {
				entry.ID = tc.ID
			}
			if tc.Type != "" {
				entry.Type = tc.Type
			}
			if tc.Function.Name != "" {
				entry.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				entry.Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return StreamResult{}, err
	}
	if tail := filter.Flush(); tail != "" {
		if err := emit(tail); err != nil {
			return StreamResult{}, err
		}
	}

	sort.Ints(toolOrder)
	calls := make([]ToolCall, 0, len(toolOrder))
	for _, idx := range toolOrder {
		tc := toolMap[idx]
		if tc.Function.Name != "" {
			if tc.ID == "" {
				tc.ID = fmt.Sprintf("call_%d", idx)
			}
			calls = append(calls, *tc)
		}
	}

	return StreamResult{
		Text:         fullText.String(),
		ToolCalls:    calls,
		FinishReason: finishReason,
	}, nil
}

// ListModels queries GET <baseURL>/models and returns sorted model IDs.
func (c Client) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.modelsURL(), nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)

	resp, err := c.httpClient(8 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, formatAPIError(resp.StatusCode, resp.Body, c.APIKey)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("openaichat: decode models: %w", err)
	}
	seen := make(map[string]struct{}, len(payload.Data))
	out := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// Probe verifies connectivity by trying GET /models first, and falling back to
// a tiny chat completion request when a proxy does not expose /models.
func (c Client) Probe(ctx context.Context) (ProbeResult, error) {
	start := time.Now()
	models, err := c.ListModels(ctx)
	if err == nil {
		return ProbeResult{
			LatencyMS: time.Since(start).Milliseconds(),
			Models:    models,
			Method:    "models",
		}, nil
	}
	// If /models returned 401/403, surface the auth error immediately instead of retrying.
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden) {
		return ProbeResult{}, err
	}
	if strings.TrimSpace(c.Model) == "" {
		return ProbeResult{}, err
	}
	start = time.Now()
	_, chatErr := c.ChatStream(ctx, StreamRequest{
		Model:     c.Model,
		Messages:  []Message{{Role: "user", Content: "ping"}},
		MaxTokens: 1,
	}, nil)
	if chatErr != nil {
		return ProbeResult{}, chatErr
	}
	return ProbeResult{
		LatencyMS: time.Since(start).Milliseconds(),
		Method:    "chat",
	}, nil
}

// Transcribe sends WAV audio bytes to an OpenAI-compatible /audio/transcriptions endpoint.
func Transcribe(ctx context.Context, httpClient *http.Client, endpointURL, apiKey, model string, wavBytes []byte) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(endpointURL), "/")
	if base == "" {
		return "", errors.New("openaichat: STT endpoint is required")
	}
	target := base
	if !strings.HasSuffix(strings.ToLower(base), "/audio/transcriptions") {
		target = NormalizeBaseURL(base) + "/audio/transcriptions"
	}
	if strings.TrimSpace(model) == "" {
		model = "whisper-1"
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", model)
	part, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	if _, err := part.Write(wavBytes); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	hc := httpClient
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", formatAPIError(resp.StatusCode, resp.Body, apiKey)
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("openaichat: decode transcription: %w", err)
	}
	return strings.TrimSpace(out.Text), nil
}

// APIError captures non-2xx HTTP failures from upstream OpenAI-compatible services.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

func formatAPIError(status int, body io.Reader, redactKey string) error {
	raw, _ := io.ReadAll(io.LimitReader(body, 8192))
	text := strings.TrimSpace(string(raw))
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	msg := ""
	if json.Unmarshal(raw, &parsed) == nil {
		if strings.TrimSpace(parsed.Error.Message) != "" {
			msg = strings.TrimSpace(parsed.Error.Message)
		} else if strings.TrimSpace(parsed.Message) != "" {
			msg = strings.TrimSpace(parsed.Message)
		}
	}
	if msg == "" {
		msg = text
	}
	if len(msg) > 240 {
		msg = msg[:240] + "…"
	}
	if redactKey != "" {
		msg = strings.ReplaceAll(msg, redactKey, "[redacted]")
	}
	return &APIError{StatusCode: status, Message: msg}
}

// thinkFilter strips <think>...</think> blocks emitted by reasoning models
// across arbitrary SSE chunk boundaries.
type thinkFilter struct {
	inThink bool
	pending strings.Builder
}

const (
	thinkOpen  = "<think>"
	thinkClose = "</think>"
)

func (f *thinkFilter) Push(delta string) string {
	f.pending.WriteString(delta)
	s := f.pending.String()
	var out strings.Builder
	for len(s) > 0 {
		if f.inThink {
			if idx := strings.Index(s, thinkClose); idx >= 0 {
				s = s[idx+len(thinkClose):]
				f.inThink = false
				continue
			}
			// Keep a short tail in case </think> spans chunks.
			keep := partialSuffixLen(s, thinkClose)
			s = s[len(s)-keep:]
			break
		}
		if idx := strings.Index(s, thinkOpen); idx >= 0 {
			out.WriteString(s[:idx])
			s = s[idx+len(thinkOpen):]
			f.inThink = true
			continue
		}
		keep := partialSuffixLen(s, thinkOpen)
		out.WriteString(s[:len(s)-keep])
		s = s[len(s)-keep:]
		break
	}
	f.pending.Reset()
	f.pending.WriteString(s)
	return out.String()
}

func (f *thinkFilter) Flush() string {
	if f.inThink {
		f.pending.Reset()
		return ""
	}
	out := f.pending.String()
	f.pending.Reset()
	return out
}

func partialSuffixLen(s, tag string) int {
	maxCheck := min(len(s), len(tag)-1)
	for n := maxCheck; n > 0; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}
