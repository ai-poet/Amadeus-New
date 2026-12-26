// Package openaitts synthesizes speech via any OpenAI-compatible
// POST /audio/speech endpoint returning 24 kHz mono PCM16 audio.
package openaitts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/internal/sentence"
	"github.com/ai-poet/amadeus-system-new/core/providers/openaichat"
	"github.com/ai-poet/amadeus-system-new/core/providers/tts/ttserr"
)

// Provider implements session.Synthesizer using OpenAI-compatible /audio/speech.
type Provider struct {
	BaseURL    string
	APIKey     string
	Model      string
	Voice      string
	HTTPClient *http.Client
}

// NewOpenAITTSProvider builds a Provider from UConfig.Tts.Config.
func NewOpenAITTSProvider(cfg map[string]any) *Provider {
	baseURL := strVal(cfg, "base_url")
	if baseURL == "" {
		baseURL = config.OpenAIChatBaseURL
	}
	model := strVal(cfg, "model")
	if model == "" {
		model = config.OpenAITTSModel
	}
	voice := strVal(cfg, "voice")
	if voice == "" {
		voice = config.OpenAITTSVoice
	}
	return &Provider{
		BaseURL: baseURL,
		APIKey:  strVal(cfg, "api_key"),
		Model:   model,
		Voice:   voice,
	}
}

func (p *Provider) speechURL() string {
	s := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if strings.HasSuffix(strings.ToLower(s), "/audio/speech") {
		return s
	}
	return openaichat.NormalizeBaseURL(s) + "/audio/speech"
}

// Synthesize consumes sentences from text and streams 24 kHz mono PCM16 bytes to emit.
func (p *Provider) Synthesize(ctx context.Context, text <-chan string, emit func([]byte) error) error {
	return p.SynthesizeWithSentenceEnd(ctx, text, emit, nil)
}

// SynthesizeWithSentenceEnd reports each completed sentence after its PCM bytes are emitted.
func (p *Provider) SynthesizeWithSentenceEnd(ctx context.Context, text <-chan string, emit func([]byte) error, end func(string) error) error {
	if text == nil || emit == nil {
		return errors.New("openai_tts requires text channel and audio sink")
	}
	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case segment, ok := <-text:
			if !ok {
				return nil
			}
			if !sentence.HasSpeakableText(segment) {
				continue
			}
			if err := p.synthesizeSentence(ctx, client, segment, emit); err != nil {
				return err
			}
			if end != nil {
				if err := end(segment); err != nil {
					return err
				}
			}
		}
	}
}

func (p *Provider) synthesizeSentence(ctx context.Context, client *http.Client, input string, emit func([]byte) error) error {
	payload := map[string]any{
		"model":           p.Model,
		"input":           input,
		"voice":           p.Voice,
		"response_format": "pcm",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.speechURL(), bytes.NewReader(body))
	if err != nil {
		return ttserr.Wrap("openai_tts", 0, "invalid TTS endpoint URL", err).WithModelVoice(p.Model, p.Voice)
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(p.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := client.Do(req)
	if err != nil {
		return ttserr.Wrap("openai_tts", 0, redact(err.Error(), p.APIKey), err).WithModelVoice(p.Model, p.Voice)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return ttserr.Wrap("openai_tts", resp.StatusCode, redact(string(raw), p.APIKey), nil).WithModelVoice(p.Model, p.Voice)
	}

	// Stream PCM16 little-endian audio, preserving even-byte alignment.
	buf := make([]byte, 8192)
	var leftover byte
	hasLeftover := false
	var emitted int64
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if hasLeftover {
				combined := make([]byte, 1+len(chunk))
				combined[0] = leftover
				copy(combined[1:], chunk)
				chunk = combined
				hasLeftover = false
			}
			if len(chunk)%2 != 0 {
				leftover = chunk[len(chunk)-1]
				hasLeftover = true
				chunk = chunk[:len(chunk)-1]
			}
			if len(chunk) > 0 {
				emitted += int64(len(chunk))
				if err := emit(chunk); err != nil {
					return err
				}
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ttserr.Wrap("openai_tts", 0, redact(rErr.Error(), p.APIKey), rErr).WithModelVoice(p.Model, p.Voice)
		}
	}
	if emitted == 0 {
		return ttserr.Wrap("openai_tts", 0, "empty PCM audio response", nil).WithModelVoice(p.Model, p.Voice)
	}
	return nil
}

func redact(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[redacted]")
}

func strVal(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
