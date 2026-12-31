package session

import (
	"encoding/json"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/session/textutil"
)

var supportedEmotions = func() map[string]struct{} {
	out := make(map[string]struct{}, len(textutil.EmotionEmoji))
	for emotion := range textutil.EmotionEmoji {
		out[emotion] = struct{}{}
	}
	return out
}()

func parseEmotionAnalysisOutput(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		raw = strings.Trim(raw, "`")
		raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "json"))
	}
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start >= 0 && end > start {
		var payload struct {
			Emotion string `json:"emotion"`
		}
		if json.Unmarshal([]byte(raw[start:end+1]), &payload) == nil {
			emotion := strings.TrimSpace(payload.Emotion)
			if _, ok := supportedEmotions[emotion]; ok {
				return emotion
			}
		}
	}
	candidate := strings.Trim(strings.TrimSpace(raw), `"'`)
	if _, ok := supportedEmotions[candidate]; ok {
		return candidate
	}
	return ""
}

// No BackgroundTaskLLM is configured by LocalConfigProvider in P1; the
// extracted keyword fallback still supplies local emotion callbacks.
func detectTurnEmotion(text string) string { return textutil.DetectEmotion(text) }
