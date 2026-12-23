package session

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode"

	util "github.com/ai-poet/amadeus-system-new/core/internal/sentence"
)

type OmniTTSMode string

const (
	OmniTTSModeAudio       OmniTTSMode = "omni_audio"
	OmniTTSModeExternalTTS OmniTTSMode = "external_tts"
)

func normalizeOmniTTSMode(value string) (OmniTTSMode, error) {
	switch OmniTTSMode(strings.ToLower(strings.TrimSpace(value))) {
	case "", OmniTTSModeAudio:
		return OmniTTSModeAudio, nil
	case OmniTTSModeExternalTTS:
		return OmniTTSModeExternalTTS, nil
	default:
		return "", fmt.Errorf("omni: 不支持的 tts_mode %q", value)
	}
}

// OmniExternalTTS 接收 transcript 增量；实现必须复用现有 TTS 合成与下行队列。
type OmniExternalTTS interface {
	AppendText(ctx context.Context, responseID, delta string) error
	Flush(ctx context.Context, responseID string) error
	Interrupt()
}

const (
	// 与重构前线上 output_segmenter 一致：最短 2 rune 才成句，单句目标上限 100 rune（软上限）。
	omniTTSSegmentMinRunes = 2
	omniTTSSegmentMaxRunes = 100
	// omniTTSForceCutRunes 是异常输入的兜底硬切：prod 的分句器只在遇到标点时切句，
	// 若上游长时间不输出任何分隔符，缓冲会一直不出声；达到该 rune 数则强制切一段。
	// 正常文本（有标点）永远不会走到这里。
	omniTTSForceCutRunes = 120
)

// splitOmniTTSSentences 复用重构前线上 internal/util/sentence.go 的 ExtractSmartSentences 口径，
// 按最短 2 rune、单句目标上限 100 rune（软上限）切分；first 为 true 时放宽逗号等作为首句分隔符以降低首包延迟。
// 每句同时带回原文切片（Display，用于字幕下发）与规范化文本（Text，用于合成）；remaining 为未消费的原文。
func splitOmniTTSSentences(buf string, first bool) (sentences []util.SmartSentence, remaining string) {
	return util.ExtractSmartSentencesWithDisplay(buf, omniTTSSegmentMinRunes, omniTTSSegmentMaxRunes, first)
}

// forceCutOmniTTSBuffer 兜底硬切：缓冲（跳过开头空白后）达到 omniTTSForceCutRunes 个 rune 仍未出现任何标点时，
// 切出该段：display 为原文切片（含开头空白），text 为去掉首尾空白后的合成文本；剩余原文继续缓冲。
func forceCutOmniTTSBuffer(buf string) (display, text, rest string) {
	runes := []rune(buf)
	lead := 0
	for lead < len(runes) && unicode.IsSpace(runes[lead]) {
		lead++
	}
	cut := lead + omniTTSForceCutRunes
	if len(runes) < cut {
		return "", "", buf
	}
	display = string(runes[:cut])
	return display, strings.TrimSpace(display), string(runes[cut:])
}

// omniTTSSegment 是一次待入队的字幕/合成片段。
type omniTTSSegment struct {
	display string // 下发前端的模型原文
	text    string // 送去合成的规范化文本，可能为空（只展示不合成）
}

// omniTTSTailSegment 把未消费的原文尾巴转成片段：原文全是空白则不下发。
func omniTTSTailSegment(raw string) (omniTTSSegment, bool) {
	if strings.TrimSpace(raw) == "" {
		return omniTTSSegment{}, false
	}
	return omniTTSSegment{display: raw, text: util.NormalizeTTSSegmentText(raw)}, true
}

// omniManagerExternalTTS adapts the extracted sentence segmenter to a
// cancellable local PCM sender; only responses with speech need a CosyVoice task.
type omniManagerExternalTTS struct {
	manager      *TTSManager
	mu           sync.Mutex
	responseID   string
	turn         *ttsTurn
	pending      strings.Builder
	pendingFirst bool
}

func (t *omniManagerExternalTTS) AppendText(ctx context.Context, responseID, delta string) error {
	t.mu.Lock()
	if t.turn == nil || t.responseID != responseID {
		if old := t.turn; old != nil {
			old.cancel()
			t.mu.Unlock()
			<-old.done
			t.mu.Lock()
			if t.turn != old {
				// An interrupt or a newer response superseded this delta.
				t.mu.Unlock()
				return nil
			}
		}
		t.responseID = responseID
		t.turn = t.manager.startTurn(ctx)
		t.pending.Reset()
		t.pendingFirst = true
	}
	turn := t.turn
	t.pending.WriteString(delta)
	var segments []omniTTSSegment
	if util.ContainsSentenceSeparator(delta, t.pendingFirst) {
		extracted, remaining := splitOmniTTSSentences(t.pending.String(), t.pendingFirst)
		t.pending.Reset()
		t.pending.WriteString(remaining)
		for _, s := range extracted {
			segments = append(segments, omniTTSSegment{display: s.Display, text: s.Text})
		}
	}
	for {
		display, text, rest := forceCutOmniTTSBuffer(t.pending.String())
		if text == "" {
			break
		}
		segments = append(segments, omniTTSSegment{display: display, text: text})
		t.pending.Reset()
		t.pending.WriteString(rest)
	}
	if len(segments) > 0 {
		t.pendingFirst = false
	}
	t.mu.Unlock()
	for _, segment := range segments {
		if err := turn.enqueue(ctx, segment); err != nil {
			return err
		}
	}
	return nil
}

func (t *omniManagerExternalTTS) Flush(ctx context.Context, responseID string) error {
	t.mu.Lock()
	turn := t.turn
	if turn == nil || t.responseID != responseID {
		t.mu.Unlock()
		return nil
	}
	tail, hasTail := omniTTSTailSegment(t.pending.String())
	t.pending.Reset()
	t.mu.Unlock()
	defer func() {
		turn.cancel()
		<-turn.done
		t.mu.Lock()
		if t.turn == turn {
			t.turn, t.responseID = nil, ""
		}
		t.mu.Unlock()
	}()
	if hasTail {
		if err := turn.enqueue(ctx, tail); err != nil {
			return err
		}
	}
	return turn.finish(ctx)
}

func (t *omniManagerExternalTTS) Interrupt() {
	t.mu.Lock()
	t.turn, t.responseID = nil, ""
	t.pending.Reset()
	turns := t.manager.activeTurns()
	t.mu.Unlock()
	// Include direct SpeakText, but never wait for output while holding
	// the bridge lock or cancel a turn that started after the snapshot.
	for _, turn := range turns {
		turn.cancel()
	}
	for _, turn := range turns {
		<-turn.done
	}
}
