package omni

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestAdapterTranslatesAudioTextEmotionAndUsage(t *testing.T) {
	adapter := &Adapter{DetectEmotion: func(text string) string {
		if text != "很高兴" {
			t.Fatalf("表情输入文本 = %q", text)
		}
		return "happy"
	}}
	pcm := []byte{1, 2, 3, 4}
	messages, err := adapter.Translate(&AudioDeltaEvent{
		ResponseID: "resp_1",
		ItemID:     "item_1",
		Delta:      base64.StdEncoding.EncodeToString(pcm),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Kind != MessageAudioFrame || messages[0].Audio.SampleRate != 24000 {
		t.Fatalf("音频消息 = %+v", messages)
	}
	if string(messages[0].Audio.PCM16) != string(pcm) {
		t.Fatalf("PCM = %v", messages[0].Audio.PCM16)
	}

	messages, err = adapter.Translate(&AudioTranscriptDeltaEvent{ResponseID: "resp_1", ItemID: "item_1", Delta: "很"})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Text.Delta != "很" {
		t.Fatalf("文本消息 = %+v", messages)
	}
	_, _ = adapter.Translate(&AudioTranscriptDeltaEvent{ResponseID: "resp_1", ItemID: "item_1", Delta: "高兴"})

	raw := `{"total_tokens":20,"input_tokens":12,"output_tokens":8,"input_tokens_details":{"cached_tokens":3,"text_tokens":4,"audio_tokens":8},"output_tokens_details":{"text_tokens":2,"audio_tokens":6,"reasoning_tokens":1}}`
	var usage ResponseUsage
	if err := json.Unmarshal([]byte(raw), &usage); err != nil {
		t.Fatal(err)
	}
	messages, err = adapter.Translate(&ResponseEvent{
		Type: EventResponseDone,
		Response: Response{
			ID:    "resp_1",
			Usage: &usage,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("done 消息数 = %d，期望 usage 和 emotion", len(messages))
	}
	got := messages[0].Usage.Usage
	if got.PromptTokens != 12 || got.CompletionTokens != 8 || got.TotalTokens != 20 ||
		got.CachedInputTokens != 3 || got.InputAudioTokens != 8 || got.OutputAudioTokens != 6 || got.ReasoningTokens != 1 {
		t.Fatalf("usage 映射 = %+v", got)
	}
	if string(got.Raw) != raw {
		t.Fatalf("Raw = %s", got.Raw)
	}
	if messages[1].Kind != MessageEmotion || messages[1].Emotion.Emotion != "happy" {
		t.Fatalf("表情消息 = %+v", messages[1])
	}
}

func TestAdapterUsageMissingDetailsDoesNotPanic(t *testing.T) {
	adapter := &Adapter{}
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("usage 缺字段时 panic: %v", recovered)
		}
	}()
	messages, err := adapter.Translate(&ResponseEvent{
		Type: EventResponseDone,
		Response: Response{
			ID: "resp_missing_details",
			Usage: &ResponseUsage{
				InputTokens:  2,
				OutputTokens: 1,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Usage == nil {
		t.Fatalf("usage 消息 = %+v", messages)
	}
	usage := messages[0].Usage.Usage
	if usage.TotalTokens != 3 || usage.InputAudioTokens != 0 || usage.OutputAudioTokens != 0 || usage.CachedInputTokens != 0 {
		t.Fatalf("缺字段 usage 应保持零值并补总量：%+v", usage)
	}
}
