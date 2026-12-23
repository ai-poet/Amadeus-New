package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

// Test the same split cases as the server bridge, but observe the local
// synthesizer's actual text stream rather than the device playback queue.
func TestOmniExternalTTSSegments(t *testing.T) {
	long := strings.Repeat("长", omniTTSForceCutRunes)
	for _, tc := range []struct {
		name         string
		deltas, want []string
	}{
		{"two sentences", []string{"你好。今天天气不错。"}, []string{"你好", "今天天气不错"}},
		{"cross delta", []string{"你好。", "今天", "天气不错。"}, []string{"你好", "今天天气不错"}},
		{"first comma", []string{"你好，今天天气不错。", "下午出门，", "记得带伞。"}, []string{"你好", "今天天气不错", "下午出门，记得带伞"}},
		{"time", []string{"现在是02：37：04。"}, []string{"现在是02：37：04"}},
		{"unfinished", []string{"你好。", "尾巴"}, []string{"你好", "尾巴"}},
		{"markdown", []string{"**你好**。", "（微笑）尾巴"}, []string{"你好", "尾巴"}},
		{"force cut", []string{long + "尾巴"}, []string{long, "尾巴"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var display strings.Builder
			var spoken []string
			manager := &TTSManager{
				transport: transport.LocalTransport{OnEvent: func(e transport.Event) error {
					if e.Kind == transport.SentenceStart {
						display.WriteString(e.Text)
					}
					return nil
				}},
				synthesizer: synthFunc(func(ctx context.Context, in <-chan string, _ func([]byte) error) error {
					for msg := range in {
						spoken = append(spoken, msg)
					}
					return ctx.Err()
				}),
			}
			bridge := &omniManagerExternalTTS{manager: manager}
			defer bridge.Interrupt()
			for _, delta := range tc.deltas {
				if err := bridge.AppendText(t.Context(), "resp", delta); err != nil {
					t.Fatal(err)
				}
			}
			if err := bridge.Flush(t.Context(), "resp"); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(spoken, tc.want) || display.String() != strings.Join(tc.deltas, "") {
				t.Fatalf("spoken=%q display=%q", spoken, display.String())
			}
		})
	}
}

func TestOmniExternalTTSChineseVoiceSkipsTranslator(t *testing.T) {
	for _, target := range []string{"", "zh"} {
		cfg, err := (config.File{
			APIKey: "fake", Role: config.Role{SystemPrompt: "用中文回答"},
			Qwen: config.Qwen{LanguageHints: []string{"zh"}, TranslateTo: target},
		}).UserConfig()
		if err != nil {
			t.Fatal(err)
		}
		manager := &TTSManager{
			targetLanguage: cfg.TTSLanguage,
			translator: translateFunc(func(context.Context, string, string) (string, error) {
				t.Error("unexpected call to qwen-mt")
				return "", nil
			}),
		}
		if got := manager.prepareTTSText(t.Context(), "**你好**，今天是12号"); got != "你好，今天是12号" {
			t.Fatalf("translateTo=%q: speech=%q", target, got)
		}
	}
}

type splitSentenceSynth struct{}

func (splitSentenceSynth) Synthesize(context.Context, <-chan string, func([]byte) error) error {
	return errors.New("expected sentence boundary callback")
}

func (splitSentenceSynth) SynthesizeWithSentenceEnd(_ context.Context, in <-chan string, emit func([]byte) error, end func(string) error) error {
	var input []string
	for text := range in {
		input = append(input, text)
	}
	if !slices.Equal(input, []string{"hello", "goodbye", "again"}) {
		return fmt.Errorf("unexpected synthesis input: %q", input)
	}
	// The provider splits the first segment, joins its tail with the next
	// segment, and omits the final boundary. Endings must never lead audio.
	for _, text := range []string{"hel", "logoodbye", ""} {
		if err := emit([]byte{1, 2}); err != nil {
			return err
		}
		if text != "" {
			if err := end(text); err != nil {
				return err
			}
		}
	}
	return nil
}

func TestOmniExternalTTSSubtitlesFollowPCM(t *testing.T) {
	var events []string
	manager := &TTSManager{
		transport: transport.LocalTransport{OnEvent: func(e transport.Event) error {
			events = append(events, string(e.Kind)+e.Text)
			return nil
		}},
		synthesizer:    splitSentenceSynth{},
		targetLanguage: "en",
		translator: translateFunc(func(_ context.Context, text, _ string) (string, error) {
			return map[string]string{"你好": "hello", "再见": "goodbye", "又见面了": "again"}[text], nil
		}),
	}
	bridge := &omniManagerExternalTTS{manager: manager}
	defer bridge.Interrupt()
	if err := bridge.AppendText(t.Context(), "response", "**你好**。再见。又见面了。😊"); err != nil {
		t.Fatal(err)
	}
	if err := bridge.Flush(t.Context(), "response"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"tts_start",
		"sentence_start**你好**。", "audio", "audio", "sentence_end**你好**。",
		"sentence_start再见。", "sentence_end再见。",
		"sentence_start又见面了。", "audio", "sentence_end又见面了。",
		"sentence_start😊", "sentence_end😊", "tts_stop",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("caption events = %q, want %q", events, want)
	}
}

func TestOmniExternalTTSInterruptDuringFlush(t *testing.T) {
	ready := make(chan struct{})
	manager := &TTSManager{
		transport: transport.LocalTransport{},
		synthesizer: synthFunc(func(ctx context.Context, in <-chan string, _ func([]byte) error) error {
			for range in {
			}
			close(ready)
			<-ctx.Done()
			return ctx.Err()
		}),
	}
	bridge := &omniManagerExternalTTS{manager: manager}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := bridge.AppendText(ctx, "old", "还没说完"); err != nil {
		t.Fatal(err)
	}
	flushed := make(chan error, 1)
	go func() { flushed <- bridge.Flush(ctx, "old") }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	bridge.Interrupt()
	if err := <-flushed; !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush = %v", err)
	}
}
