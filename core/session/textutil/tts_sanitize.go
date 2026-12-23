package textutil

import (
	"regexp"
	"strings"

	"github.com/ai-poet/amadeus-system-new/core/internal/emoji"
)

// 成对出现、内容整体丢弃的括号。语音场景下这类内容基本都是旁白、
// 动作描写或补充注释，念出来只会破坏角色感。
var ttsDropBrackets = [][2]rune{
	{'（', '）'},
	{'(', ')'},
	{'【', '】'},
	{'[', ']'},
	{'〔', '〕'},
}

// 强调标记：只去标记、保留内容。**重点** 里的"重点"是要说的话，不能连内容一起删。
var ttsEmphasisMarkers = []string{"**", "__", "~~", "`"}

var (
	// *叹了口气* —— 单星号包裹，roleplay 里的动作描写，整体丢弃。
	// 要求内容至少含一个字母/汉字，避免把 "2*3*4" 这类算式误判成标记。
	ttsSingleAsteriskRe = regexp.MustCompile(`\*([^*\n]*\p{L}[^*\n]*)\*`)

	// 行首 Markdown 结构。都要求分隔符后跟空白，
	// 这样 "1.5米"、"-5度" 这类正常文本不会被当成列表项。
	ttsHeadingRe = regexp.MustCompile(`(?m)^[ \t]*#{1,6}[ \t]*`)
	ttsQuoteRe   = regexp.MustCompile(`(?m)^[ \t]*>+[ \t]*`)
	ttsBulletRe  = regexp.MustCompile(`(?m)^[ \t]*[-*+][ \t]+`)
	ttsOrderedRe = regexp.MustCompile(`(?m)^[ \t]*\d+[.、)][ \t]+`)

	ttsMultiSpaceRe = regexp.MustCompile(`[ \t]{2,}`)
)

// SanitizeForTTS 剥离不该被念出来的排版标记：括号里的动作描写、Markdown
// 结构与强调符号、行内 emoji。中文标点和数字一律保留（"12:30" 不能被动）。
//
// 只影响送去合成的文本，下发给端上的显示文本走另一条路。
// 清洗后若为空则返回原文——宁可念得难听，也不能让设备突然静默。
func SanitizeForTTS(text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}

	out := text

	// 顺序有讲究：先摘掉 ** 再处理单星号，否则 "**加粗**" 会被单星号规则
	// 从中间匹配成 "*加粗*" 而连内容一起删掉。
	for _, marker := range ttsEmphasisMarkers {
		out = strings.ReplaceAll(out, marker, "")
	}

	out = ttsHeadingRe.ReplaceAllString(out, "")
	out = ttsQuoteRe.ReplaceAllString(out, "")
	out = ttsBulletRe.ReplaceAllString(out, "")
	out = ttsOrderedRe.ReplaceAllString(out, "")

	for _, pair := range ttsDropBrackets {
		out = dropBracketedText(out, pair[0], pair[1])
	}

	out = ttsSingleAsteriskRe.ReplaceAllString(out, "")
	out = dropDecorativeRunes(out)
	out = strings.TrimSpace(ttsMultiSpaceRe.ReplaceAllString(out, " "))

	if out == "" {
		return text
	}
	return out
}

// dropBracketedText 按嵌套深度丢弃成对括号及其内容。
// 括号跨行通常意味着根本没配对好，这种情况把已跳过的内容原样吐回去，
// 避免一个漏写的右括号吞掉后面整段话。
func dropBracketedText(text string, open, close rune) string {
	if !strings.ContainsRune(text, open) || !strings.ContainsRune(text, close) {
		return text
	}

	runes := []rune(text)
	var b strings.Builder
	b.Grow(len(text))

	depth := 0
	start := -1
	for i, r := range runes {
		switch {
		case r == open:
			if depth == 0 {
				start = i
			}
			depth++
		case r == close && depth > 0:
			depth--
			if depth == 0 {
				start = -1
			}
		case r == '\n' && depth > 0:
			b.WriteString(string(runes[start:i]))
			b.WriteRune(r)
			depth = 0
			start = -1
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	if depth > 0 && start >= 0 {
		b.WriteString(string(runes[start:]))
	}

	return b.String()
}

// dropDecorativeRunes 清掉 emoji 与落单的括号符号。
// 落单括号多半来自没闭合的动作描写，留着会让 TTS 读出奇怪的停顿。
// 不动 '*' 和 '#'：删了会把 "2*3"、"C#" 念错，代价大于收益。
func dropDecorativeRunes(text string) string {
	return strings.Map(func(r rune) rune {
		if isDecorativeRune(r) {
			return -1
		}
		return r
	}, text)
}

func isDecorativeRune(r rune) bool {
	if emoji.Is(r) {
		return true
	}
	switch r {
	case '（', '）', '(', ')', '【', '】', '[', ']', '〔', '〕':
		return true
	case 0x200D: // zero width joiner
		return true
	}
	// 变体选择符与区域指示符（旗帜），跟在 emoji 后面容易留下孤儿字符
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0x1F1E6 && r <= 0x1F1FF)
}
