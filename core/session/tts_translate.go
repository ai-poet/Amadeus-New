package session

import (
	"context"
	"strings"

	log "github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/internal/sentence"
	"github.com/ai-poet/amadeus-system-new/core/session/textutil"
)

// Keep subtitles in the model's language. Only the cleaned synthesis text is
// sent through the qwen-mt translation path, as in the server pipeline.
func (t *TTSManager) prepareTTSText(ctx context.Context, text string) string {
	text = strings.TrimSpace(textutil.SanitizeForTTS(text))
	if !sentence.HasSpeakableText(text) {
		return ""
	}
	if t.translator == nil || t.targetLanguage == "" {
		return text
	}
	translated, err := t.translator.Translate(ctx, text, qwenMTTargetLang(t.targetLanguage))
	if err != nil || !sentence.HasSpeakableText(translated) {
		if ctx.Err() == nil {
			log.Warnf("TTS translation unavailable; synthesizing original text: %v", err)
		}
		return text
	}
	return strings.TrimSpace(translated)
}

func qwenMTTargetLang(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "ja-jp", "japanese":
		return "ja"
	case "zh-cn", "chinese":
		return "zh"
	case "en-us", "en-gb", "english":
		return "en"
	default:
		return strings.TrimSpace(lang)
	}
}
