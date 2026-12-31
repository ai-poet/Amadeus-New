// Package sentence splits streaming assistant text into speakable TTS segments
// and normalizes punctuation/emoji/markdown before synthesis.
package sentence

import (
	"strings"
	"unicode"

	"github.com/ai-poet/amadeus-system-new/core/internal/emoji"
)

var (
	// punctuationMap 句子结束和暂停的标点符号映射
	punctuationMap = map[rune]bool{
		'。':  true,
		'？':  true,
		'！':  true,
		'；':  true,
		'：':  true,
		'\n': true,
		'.':  true,
		'?':  true,
		'!':  true,
		';':  true,
	}

	// firstPunctuation 首次处理时使用的标点符号映射（包含逗号）
	firstPunctuation = map[rune]bool{
		'，':  true,
		',':  true,
		'、':  true,
		'~':  true,
		'。':  true,
		'？':  true,
		'！':  true,
		'；':  true,
		'：':  true,
		'\n': true,
		'.':  true,
		'?':  true,
		'!':  true,
		';':  true,
	}
)

// trimSpaceRunes 去除首尾空白字符
func trimSpaceRunes(text []rune) []rune {
	start, end := 0, len(text)-1

	for start <= end && (text[start] == ' ' || text[start] == '\t' || text[start] == '\n') {
		start++
	}

	for end >= start && (text[end] == ' ' || text[end] == '\t' || text[end] == '\n') {
		end--
	}

	if start > end {
		return nil
	}
	return text[start : end+1]
}

func isPythonTTSBoundaryRune(r rune) bool {
	switch r {
	case '，', ',', '。', '.', '！', '!', '-', '－', '、', '`', '｀':
		return true
	}
	if unicode.IsSpace(r) {
		return true
	}
	return emoji.Is(r)
}

// NormalizeTTSSegmentText mirrors Python textUtils.get_string_no_punctuation_or_emoji.
// It only trims protocol boundary characters; punctuation inside a sentence is preserved.
func NormalizeTTSSegmentText(text string) string {
	runes := []rune(text)
	start := 0
	for start < len(runes) && isPythonTTSBoundaryRune(runes[start]) {
		start++
	}
	end := len(runes)
	for end > start && isPythonTTSBoundaryRune(runes[end-1]) {
		end--
	}
	return string(runes[start:end])
}

// HasSpeakableText distinguishes words and numbers from display-only
// punctuation, whitespace and emoji, including numeric keycap sequences.
func HasSpeakableText(text string) bool {
	for i, r := range text {
		if r >= '0' && r <= '9' && strings.HasPrefix(strings.TrimPrefix(text[i+1:], "\ufe0f"), "\u20e3") {
			continue
		}
		if !emoji.Is(r) && (unicode.IsLetter(r) || unicode.IsNumber(r)) {
			return true
		}
	}
	return false
}

func isDigitAdjacentColon(text []rune, pos int) bool {
	if pos < 0 || pos >= len(text) {
		return false
	}

	colon := text[pos]
	if colon != ':' && colon != '：' {
		return false
	}

	if pos == 0 || !unicode.IsDigit(text[pos-1]) {
		return false
	}

	if pos == len(text)-1 {
		return true
	}

	return unicode.IsDigit(text[pos+1])
}

// findNextSplitPoint 查找下一个分割点
func findNextSplitPoint(text []rune, startPos int, maxLen int, separatorMap map[rune]bool) int {
	// 计算查找的结束位置
	endPos := startPos + maxLen
	if endPos > len(text) {
		endPos = len(text)
	}

	// 从前向后查找
	for i := startPos; i < endPos; i++ {
		// 检查是否是换行符，同时检查下一行是否是序号
		if text[i] == '\n' {
			nextPos := i + 1
			// 跳过空白字符
			for nextPos < endPos && (text[nextPos] == ' ' || text[nextPos] == '\t') {
				nextPos++
			}
			// 检查是否是序号开始
			if nextPos < endPos-2 && text[nextPos] >= '0' && text[nextPos] <= '9' {
				return i
			}
			continue
		}

		// 使用map检查是否是标点符号
		if separatorMap[text[i]] {
			if isDigitAdjacentColon(text, i) {
				continue
			}
			return i
		}
	}

	// 如果在maxLen范围内没找到，尝试在更大范围内查找
	if endPos < len(text) {
		for i := endPos; i < len(text); i++ {
			if text[i] == '\n' {
				return i
			}
			if separatorMap[text[i]] {
				if isDigitAdjacentColon(text, i) {
					continue
				}
				return i
			}
		}
	}

	return -1
}

// ExtractSmartSentences 智能提取句子
// text: 待处理的文本
// minLen: 最小句子长度
// maxLen: 最大句子长度
// isFirst: 是否为首次处理（首次处理时允许使用逗号作为分隔符）
func ExtractSmartSentences(text string, minLen, maxLen int, isFirst bool) (sentences []string, remaining string) {
	// 当isFirst为true时, 放宽到逗号作为分隔符
	separatorMap := punctuationMap
	if isFirst {
		separatorMap = firstPunctuation
	}
	// 预分配一个合理的切片容量
	estimatedCount := len(text) / 50
	if estimatedCount < 10 {
		estimatedCount = 10
	}
	sentences = make([]string, 0, estimatedCount)

	// 一次性转换为rune切片
	currentRunes := []rune(text)
	startPos := 0

	for startPos < len(currentRunes) {
		// 跳过开头的空白字符
		for startPos < len(currentRunes) && (currentRunes[startPos] == ' ' || currentRunes[startPos] == '\t' || currentRunes[startPos] == '\n') {
			startPos++
		}

		if startPos >= len(currentRunes) {
			break
		}

		// 查找下一个分割点
		splitPos := findNextSplitPoint(currentRunes, startPos, maxLen, separatorMap)
		if splitPos == -1 {
			// 没有找到分割点，将剩余文本作为remaining
			segment := trimSpaceRunes(currentRunes[startPos:])
			if len(segment) > 0 {
				remaining = string(segment)
			}
			break
		}

		// 收集并处理当前段落
		segment := trimSpaceRunes(currentRunes[startPos : splitPos+1])

		// 检查段落是否满足最小长度要求且以标点符号结尾
		if len(segment) >= minLen && separatorMap[segment[len(segment)-1]] {
			if normalized := NormalizeTTSSegmentText(string(segment)); normalized != "" {
				sentences = append(sentences, normalized)
			}
		} else {
			// 如果不满足条件，将其添加到remaining中
			if len(segment) > 0 {
				if len(remaining) > 0 {
					remaining += " "
				}
				remaining += string(segment)
			}
		}

		startPos = splitPos + 1
	}

	return sentences, remaining
}

// SmartSentence 是保留原文的断句结果。
//   - Display：对应的原始文本切片，逐字符保留空白、换行、标点、Markdown 标记（#、列表序号、反引号等），
//     用于下发给客户端展示；
//   - Text：NormalizeTTSSegmentText 规范化后的合成文本，与 ExtractSmartSentences 的输出口径一致。
type SmartSentence struct {
	Display string
	Text    string
}

// ExtractSmartSentencesWithDisplay 与 ExtractSmartSentences 使用相同的分割点与成句条件，
// 但同时返回每句的原始文本切片，且 remaining 是未消费的原始文本（不裁剪空白、不丢换行）。
//
// 不变式：所有 sentences[i].Display 依次拼接再接上 remaining，严格等于输入 text。
//
// 与 ExtractSmartSentences 的差异仅在于不成句片段的去向：旧实现把它们挪到 remaining 末尾
// （导致后续句子先于它们输出、原文顺序被打乱）；这里把它们按原文顺序并入下一个成句片段，
// 该句 Text 为整段原文的规范化结果。没有含可读内容的不成句片段时，Text 与 ExtractSmartSentences 完全一致。
func ExtractSmartSentencesWithDisplay(text string, minLen, maxLen int, isFirst bool) (sentences []SmartSentence, remaining string) {
	separatorMap := punctuationMap
	if isFirst {
		separatorMap = firstPunctuation
	}

	runes := []rune(text)
	consumed := 0 // runes[:consumed] 已经作为某句的 Display 输出
	startPos := 0
	for startPos < len(runes) {
		// 跳过开头的空白字符（这些空白仍保留在下一句的 Display 里）
		for startPos < len(runes) && (runes[startPos] == ' ' || runes[startPos] == '\t' || runes[startPos] == '\n') {
			startPos++
		}
		if startPos >= len(runes) {
			break
		}

		splitPos := findNextSplitPoint(runes, startPos, maxLen, separatorMap)
		if splitPos == -1 {
			break
		}

		segment := trimSpaceRunes(runes[startPos : splitPos+1])
		end := splitPos + 1
		startPos = end

		// 成句条件与 ExtractSmartSentences 保持一致
		if len(segment) < minLen || !separatorMap[segment[len(segment)-1]] {
			continue
		}
		if NormalizeTTSSegmentText(string(segment)) == "" {
			continue
		}

		display := string(runes[consumed:end])
		sentences = append(sentences, SmartSentence{
			Display: display,
			Text:    NormalizeTTSSegmentText(display),
		})
		consumed = end
	}

	return sentences, string(runes[consumed:])
}

// ContainsSentenceSeparator 判断字符串中是否包含分隔符（句子结束或暂停标点符号）
func ContainsSentenceSeparator(s string, isFirst bool) bool {
	separatorMap := punctuationMap
	if isFirst {
		separatorMap = firstPunctuation
	}

	runes := []rune(s)
	for i, r := range runes {
		if !separatorMap[r] {
			continue
		}
		if isDigitAdjacentColon(runes, i) {
			continue
		}
		return true
	}

	return false
}
