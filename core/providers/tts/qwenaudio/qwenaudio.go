// Package qwenaudio streams DashScope CosyVoice PCM over WebSocket.
package qwenaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/internal/sentence"
	"github.com/ai-poet/amadeus-system-new/core/providers/tts/ttserr"
)

const (
	DefaultWSURLBeijing   = config.TTSInferenceURL
	DefaultWSURLSingapore = "wss://ap-southeast-1.maas.qianwenaiapi.com/api-ws/v1/inference"
	DefaultModel          = config.TTSModel
	DefaultVoice          = config.TTSVoice
	DefaultFormat         = "pcm"
	DefaultSampleRate     = config.TTSSampleRate
	DefaultRegion         = "beijing"
)

type QwenAudioTTSProvider struct {
	apiKey        string
	WSURL         string
	Workspace     string
	Model         string
	Voice         string
	Format        string
	SampleRate    int
	Instruction   string
	LanguageHints []string
	Rate, Pitch   float64
	Volume        int
}

type wsCommand struct {
	Header  wsCommandHeader  `json:"header"`
	Payload wsCommandPayload `json:"payload"`
}

type wsCommandHeader struct {
	Action    string `json:"action"`
	TaskID    string `json:"task_id"`
	Streaming string `json:"streaming,omitempty"`
}

type wsCommandPayload struct {
	TaskGroup  string          `json:"task_group,omitempty"`
	Task       string          `json:"task,omitempty"`
	Function   string          `json:"function,omitempty"`
	Model      string          `json:"model,omitempty"`
	Parameters *wsRunTaskParam `json:"parameters,omitempty"`
	Input      map[string]any  `json:"input"`
}

type wsRunTaskParam struct {
	TextType      string   `json:"text_type"`
	Voice         string   `json:"voice"`
	Format        string   `json:"format"`
	SampleRate    int      `json:"sample_rate"`
	Rate          float64  `json:"rate,omitempty"`
	Pitch         float64  `json:"pitch,omitempty"`
	Volume        int      `json:"volume,omitempty"`
	LanguageHints []string `json:"language_hints,omitempty"`
	Instruction   string   `json:"instruction,omitempty"`
}

type wsEventMessage struct {
	Header struct {
		TaskID       string `json:"task_id"`
		Event        string `json:"event"`
		ErrorCode    string `json:"error_code"`
		ErrorMessage string `json:"error_message"`
	} `json:"header"`
	Payload struct {
		Output struct {
			Type         string `json:"type"`
			OriginalText string `json:"original_text"`
			Sentence     *struct {
				Index int `json:"index"`
			} `json:"sentence,omitempty"`
		} `json:"output"`
	} `json:"payload"`
}

func NewQwenAudioTTSProvider(cfg map[string]any) *QwenAudioTTSProvider {
	endpoint := strFromMap(cfg, "ws_url")
	if endpoint == "" {
		endpoint = DefaultWSURLBeijing
		if strings.EqualFold(strFromMap(cfg, "region"), "singapore") {
			endpoint = DefaultWSURLSingapore
		}
	}
	hints := parseLanguageHints(cfg["language_hints"])
	if len(hints) == 0 {
		hints = []string{"zh"}
	}
	return &QwenAudioTTSProvider{
		apiKey: firstNonEmpty(strFromMap(cfg, "api_key"), strFromMap(cfg, "access_token")),
		WSURL:  endpoint, Workspace: strFromMap(cfg, "workspace"),
		Model:       firstNonEmpty(strFromMap(cfg, "model"), DefaultModel),
		Voice:       firstNonEmpty(strFromMap(cfg, "voice"), DefaultVoice),
		Format:      firstNonEmpty(strFromMap(cfg, "format"), DefaultFormat),
		SampleRate:  intFromMap(cfg, "sample_rate", DefaultSampleRate),
		Instruction: strFromMap(cfg, "instruction"), LanguageHints: hints,
		Rate: floatFromMap(cfg, "rate", 0), Pitch: floatFromMap(cfg, "pitch", 0),
		Volume: intFromMap(cfg, "volume", 0),
	}
}

func (p *QwenAudioTTSProvider) IsValid() bool {
	return p.apiKey != "" && p.Format == "pcm" && p.SampleRate > 0
}

// Synthesize starts one duplex task at the first speakable input. Closing
// an empty stream is a no-op, not a zero-byte synthesis failure.
func (p *QwenAudioTTSProvider) Synthesize(ctx context.Context, text <-chan string, emit func([]byte) error) error {
	return p.SynthesizeWithSentenceEnd(ctx, text, emit, nil)
}

// SynthesizeWithSentenceEnd reports the provider's original synthesis text
// after its PCM frames. Both callbacks run serially on the WebSocket reader.
func (p *QwenAudioTTSProvider) SynthesizeWithSentenceEnd(ctx context.Context, text <-chan string, emit func([]byte) error, end func(string) error) error {
	if !p.IsValid() || text == nil || emit == nil {
		return errors.New("qwen_audio_tts needs an API key, PCM format, sample rate, text and audio sink")
	}
	first, err := nextText(ctx, text)
	if err != nil || first == "" {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	headers := http.Header{"Authorization": {"Bearer " + p.apiKey}}
	if p.Workspace != "" {
		headers.Set("X-DashScope-WorkSpace", p.Workspace)
	}
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 10 * time.Second
	conn, resp, err := dialer.DialContext(ctx, p.WSURL, headers)
	if err != nil {
		status, body := 0, ""
		if resp != nil {
			status = resp.StatusCode
			if resp.Body != nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				body = strings.ReplaceAll(string(raw), p.apiKey, "[redacted]")
				_ = resp.Body.Close()
			}
		}
		return ttserr.Wrap("qwen_audio", status, body, err).WithModelVoice(p.Model, p.Voice)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	conn.SetReadLimit(4 << 20)
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	command := func(action string, payload wsCommandPayload) error {
		if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		return conn.WriteJSON(wsCommand{
			Header:  wsCommandHeader{Action: action, TaskID: id, Streaming: "duplex"},
			Payload: payload,
		})
	}
	providerErr := func(message string, err error) error {
		return ttserr.Wrap("qwen_audio", 0, strings.ReplaceAll(message, p.apiKey, "[redacted]"), err).WithModelVoice(p.Model, p.Voice)
	}
	if err := command("run-task", wsCommandPayload{
		TaskGroup: "audio", Task: "tts", Function: "SpeechSynthesizer", Model: p.Model,
		Parameters: &wsRunTaskParam{
			TextType: "PlainText", Voice: p.Voice, Format: p.Format, SampleRate: p.SampleRate,
			Rate: p.Rate, Pitch: p.Pitch, Volume: p.Volume, LanguageHints: p.LanguageHints, Instruction: p.Instruction,
		},
		Input: map[string]any{},
	}); err != nil {
		return providerErr("", err)
	}

	var writer <-chan error
	var total, lastEnd int64
	var currentText string
	for {
		kind, raw, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if writer != nil {
				select {
				case writeErr := <-writer:
					writer = nil
					if writeErr != nil {
						return providerErr("", writeErr)
					}
				default:
				}
			}
			return providerErr("", err)
		}
		if kind == websocket.BinaryMessage {
			if writer == nil {
				return providerErr("received PCM before task-started", nil)
			}
			if len(raw) != 0 {
				total += int64(len(raw))
				if err := emit(raw); err != nil {
					return err
				}
			}
			continue
		}
		var event wsEventMessage
		if err := json.Unmarshal(raw, &event); err != nil {
			return providerErr("invalid event JSON", err)
		}
		if event.Header.TaskID != "" && event.Header.TaskID != id {
			return providerErr("unexpected task_id", nil)
		}
		switch event.Header.Event {
		case "task-started":
			if writer != nil {
				continue
			}
			done := make(chan error, 1)
			writer = done
			defer func() {
				cancel()
				_ = conn.Close()
				if writer != nil {
					<-writer
				}
			}()
			go func() {
				writeErr := writeText(ctx, first, text, command)
				done <- writeErr
				if writeErr != nil {
					_ = conn.Close()
				}
			}()
		case "result-generated":
			output := event.Payload.Output
			switch output.Type {
			case "sentence-begin":
				currentText = output.OriginalText
			case "sentence-end":
				original := firstNonEmpty(output.OriginalText, currentText)
				currentText = ""
				if end != nil && total > lastEnd && original != "" {
					if err := end(original); err != nil {
						return err
					}
				}
				lastEnd = total
			}
		case "task-finished":
			if total == 0 || total%2 != 0 {
				return providerErr("task finished without valid PCM16 audio", nil)
			}
			return nil
		case "task-failed":
			return providerErr(event.Header.ErrorCode+" "+event.Header.ErrorMessage, nil)
		}
	}
}

func nextText(ctx context.Context, input <-chan string) (string, error) {
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case text, ok := <-input:
			if !ok || sentence.HasSpeakableText(text) {
				return text, ctx.Err()
			}
		}
	}
}

func writeText(ctx context.Context, text string, input <-chan string, command func(string, wsCommandPayload) error) error {
	for text != "" {
		if err := command("continue-task", wsCommandPayload{Input: map[string]any{"text": text}}); err != nil {
			return err
		}
		var err error
		text, err = nextText(ctx, input)
		if err != nil {
			return err
		}
	}
	return command("finish-task", wsCommandPayload{Input: map[string]any{}})
}

func strFromMap(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

func intFromMap(m map[string]interface{}, key string, def int) int {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return def
		}
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f)
		}
	}
	return def
}

func floatFromMap(m map[string]interface{}, key string, def float64) float64 {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return def
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return def
}

func parseLanguageHints(raw interface{}) []string {
	if raw == nil {
		return nil
	}
	var out []string
	switch v := raw.(type) {
	case string:
		for _, part := range strings.Split(v, ",") {
			if t := strings.TrimSpace(part); t != "" {
				out = append(out, t)
			}
		}
	case []string:
		for _, item := range v {
			if t := strings.TrimSpace(item); t != "" {
				out = append(out, t)
			}
		}
	case []interface{}:
		for _, item := range v {
			if item == nil {
				continue
			}
			if t := strings.TrimSpace(fmt.Sprint(item)); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
