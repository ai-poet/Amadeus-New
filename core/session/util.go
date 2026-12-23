package session

import (
	"strings"
	"unicode"

	configtypes "github.com/ai-poet/amadeus-system-new/core/config"
)

// removePunctuation 移除文本中的标点符号
func removePunctuation(text string) string {
	// 创建一个字符串构建器
	var builder strings.Builder
	builder.Grow(len(text))

	for _, r := range text {
		if !unicode.IsPunct(r) && !unicode.IsSpace(r) {
			builder.WriteRune(r)
		}
	}

	return builder.String()
}

// isWakeupWord 检查文本是否是唤醒词
func isWakeupWord(text string) bool {
	return isWakeupWordWithConfig(text, configtypes.UConfig{})
}

func isWakeupWordWithConfig(text string, config configtypes.UConfig) bool {
	text = normalizeWakeupText(text)
	if text == "" {
		return false
	}

	wakeupWords := configuredWakeupWords(config)
	for _, word := range wakeupWords {
		word = normalizeWakeupText(word)
		if word == "" {
			continue
		}
		if strings.Contains(text, word) {
			return true
		}
		wordRunes := []rune(word)
		if len(wordRunes) < 2 {
			continue
		}
		matched := 0
		for _, r := range wordRunes {
			if strings.ContainsRune(text, r) {
				matched++
			}
		}
		if float64(matched)/float64(len(wordRunes)) >= 0.5 {
			return true
		}
	}
	return false
}

func configuredWakeupWords(config configtypes.UConfig) []string {
	seen := make(map[string]struct{})
	words := make([]string, 0, 4)
	add := func(word string) {
		word = strings.TrimSpace(word)
		if word == "" {
			return
		}
		if _, ok := seen[word]; ok {
			return
		}
		seen[word] = struct{}{}
		words = append(words, word)
	}

	add(config.WakeWord)
	globalWords := []string{"小智", "小知", "你好小智", "你好小灵"}
	for _, word := range globalWords {
		add(word)
	}
	return words
}

func normalizeWakeupText(text string) string {
	var builder strings.Builder
	builder.Grow(len(text))
	for _, r := range text {
		if unicode.IsPunct(r) || unicode.IsSpace(r) {
			continue
		}
		builder.WriteRune(unicode.ToLower(r))
	}
	return builder.String()
}
