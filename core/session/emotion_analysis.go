package session

import (
	"encoding/json"
	"fmt"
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

const emotionAnalysisPrompt = `你是一个情感分析专家。请分析文本的情感，并返回最匹配的情感类型。
可选值：neutral, happy, laughing, funny, sad, angry, crying, loving, embarrassed, surprised, listen_song, thinking, winking, cool, relaxed, sing, kissy, confident, sleepy, silly, confused。
只返回包含 emotion 字段的 JSON 对象。`

func emotionResponseFormat() map[string]interface{} {
	values := make([]string, 0, len(supportedEmotions))
	for _, emotion := range []string{
		"neutral", "happy", "laughing", "funny", "sad", "angry", "crying", "loving",
		"embarrassed", "surprised", "listen_song", "thinking", "winking", "cool", "relaxed",
		"sing", "kissy", "confident", "sleepy", "silly", "confused",
	} {
		values = append(values, emotion)
	}
	return map[string]interface{}{
		"type": "json_schema",
		"json_schema": map[string]interface{}{
			"name":   "emotion_analysis",
			"strict": true,
			"schema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"emotion": map[string]interface{}{"type": "string", "enum": values},
				},
				"required":             []string{"emotion"},
				"additionalProperties": false,
			},
		},
	}
}

func buildEmotionAnalysisMessages(text string) []*chatMessage {
	return []*chatMessage{
		{Role: roleSystem, Content: emotionAnalysisPrompt},
		{Role: roleUser, Content: fmt.Sprintf("请分析这段文本的情感：%s", text)},
	}
}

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
