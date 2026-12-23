package omni

import (
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
)

const UpstreamSampleRate = 24000

type MessageKind string

const (
	MessageAudioFrame MessageKind = "audio_frame"
	MessageTextDelta  MessageKind = "text_delta"
	MessageEmotion    MessageKind = "emotion"
	MessageUsage      MessageKind = "usage"
)

type AudioFrameMessage struct {
	ResponseID string
	ItemID     string
	PCM16      []byte
	SampleRate int
}

type TextDeltaMessage struct {
	ResponseID string
	ItemID     string
	Delta      string
}

type EmotionMessage struct {
	ResponseID string
	Emotion    string
}

// Usage is upstream token telemetry; there is no local billing.
type Usage struct {
	PromptTokens, CompletionTokens, TotalTokens          int64
	InputAudioTokens, OutputAudioTokens, ReasoningTokens int64
	CachedInputTokens, CachedAudioInputTokens            int64
	Raw                                                  []byte
}

type UsageMessage struct {
	ResponseID string
	Usage      Usage
}

type Message struct {
	Kind    MessageKind
	Audio   *AudioFrameMessage
	Text    *TextDeltaMessage
	Emotion *EmotionMessage
	Usage   *UsageMessage
}

// Adapter 只翻译官方上游事件。DetectEmotion 由 chat 注入现有表情识别器。
type Adapter struct {
	DetectEmotion func(string) string

	mu                   sync.Mutex
	transcriptResponseID string
	transcript           strings.Builder
}

func (a *Adapter) Translate(event any) ([]Message, error) {
	switch value := event.(type) {
	case *AudioDeltaEvent:
		pcm, err := base64.StdEncoding.DecodeString(value.Delta)
		if err != nil {
			return nil, fmt.Errorf("omni: 解码 response.audio.delta: %w", err)
		}
		if len(pcm) == 0 {
			return nil, nil
		}
		return []Message{{
			Kind: MessageAudioFrame,
			Audio: &AudioFrameMessage{
				ResponseID: value.ResponseID,
				ItemID:     value.ItemID,
				PCM16:      pcm,
				SampleRate: UpstreamSampleRate,
			},
		}}, nil
	case *AudioTranscriptDeltaEvent:
		a.mu.Lock()
		if a.transcriptResponseID != value.ResponseID {
			a.transcriptResponseID = value.ResponseID
			a.transcript.Reset()
		}
		a.transcript.WriteString(value.Delta)
		a.mu.Unlock()
		if value.Delta == "" {
			return nil, nil
		}
		return []Message{{
			Kind: MessageTextDelta,
			Text: &TextDeltaMessage{
				ResponseID: value.ResponseID,
				ItemID:     value.ItemID,
				Delta:      value.Delta,
			},
		}}, nil
	case *ResponseEvent:
		if value.Type != EventResponseDone {
			return nil, nil
		}
		return a.translateResponseDone(value), nil
	default:
		return nil, nil
	}
}

func (a *Adapter) translateResponseDone(event *ResponseEvent) []Message {
	messages := make([]Message, 0, 2)
	if event.Response.Usage != nil {
		messages = append(messages, Message{
			Kind: MessageUsage,
			Usage: &UsageMessage{
				ResponseID: event.Response.ID,
				Usage:      usageFromRealtime(event.Response.Usage),
			},
		})
	}

	a.mu.Lock()
	transcript := a.transcript.String()
	sameResponse := a.transcriptResponseID == event.Response.ID
	a.transcriptResponseID = ""
	a.transcript.Reset()
	a.mu.Unlock()
	if sameResponse && a.DetectEmotion != nil {
		if emotion := a.DetectEmotion(transcript); emotion != "" {
			messages = append(messages, Message{
				Kind: MessageEmotion,
				Emotion: &EmotionMessage{
					ResponseID: event.Response.ID,
					Emotion:    emotion,
				},
			})
		}
	}
	return messages
}

// UsageFromResponseUsage 将 Realtime response.usage 转为本地诊断用量。
func UsageFromResponseUsage(usage *ResponseUsage) Usage {
	return usageFromRealtime(usage)
}

func usageFromRealtime(usage *ResponseUsage) Usage {
	result := Usage{
		PromptTokens:     int64(usage.InputTokens),
		CompletionTokens: int64(usage.OutputTokens),
		TotalTokens:      int64(usage.TotalTokens),
		Raw:              append([]byte(nil), usage.Raw...),
	}
	if result.TotalTokens == 0 {
		result.TotalTokens = result.PromptTokens + result.CompletionTokens
	}
	if usage.InputTokenDetails != nil {
		result.InputAudioTokens = int64(usage.InputTokenDetails.AudioTokens)
		if usage.InputTokenDetails.CachedTokensDetails != nil &&
			(usage.InputTokenDetails.CachedTokensDetails.TextTokens > 0 || usage.InputTokenDetails.CachedTokensDetails.AudioTokens > 0) {
			result.CachedInputTokens = int64(usage.InputTokenDetails.CachedTokensDetails.TextTokens)
			result.CachedAudioInputTokens = int64(usage.InputTokenDetails.CachedTokensDetails.AudioTokens)
		} else {
			result.CachedInputTokens = int64(usage.InputTokenDetails.CachedTokens)
		}
	}
	if usage.OutputTokenDetails != nil {
		result.OutputAudioTokens = int64(usage.OutputTokenDetails.AudioTokens)
		result.ReasoningTokens = int64(usage.OutputTokenDetails.ReasoningTokens)
	}
	return result
}
