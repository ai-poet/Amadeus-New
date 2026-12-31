// Package textutil provides emotion/emoji classification and TTS text
// sanitization helpers shared across session engines.
package textutil

import "strings"

var EmotionEmoji = map[string]string{
	"neutral": "😶", "happy": "🙂", "laughing": "😆", "funny": "😂",
	"sad": "😔", "angry": "😠", "crying": "😭", "loving": "😍",
	"embarrassed": "😳", "surprised": "😲", "listen_song": "🎧", "thinking": "🤔",
	"winking": "😉", "cool": "😎", "relaxed": "😌", "sing": "🤤",
	"kissy": "😘", "confident": "😏", "sleepy": "😴", "silly": "😜", "confused": "🙄",
}

var emotionKeywords = map[string][]string{
	"happy":       {"开心", "高兴", "快乐", "愉快", "幸福", "满意", "棒", "好", "不错", "完美", "棒极了", "太好了", "好呀", "好的", "happy", "joy", "great", "good", "nice", "awesome", "fantastic", "wonderful"},
	"laughing":    {"哈哈", "哈哈哈", "呵呵", "嘿嘿", "嘻嘻", "笑死", "太好笑了", "笑死我了", "lol", "lmao", "haha", "hahaha", "hehe", "rofl", "funny", "laugh"},
	"funny":       {"搞笑", "滑稽", "逗", "幽默", "笑点", "段子", "笑话", "太逗了", "hilarious", "joke", "comedy"},
	"sad":         {"伤心", "难过", "悲哀", "悲伤", "忧郁", "郁闷", "沮丧", "失望", "想哭", "难受", "不开心", "唉", "呜呜", "sad", "upset", "unhappy", "depressed", "sorrow", "gloomy"},
	"angry":       {"生气", "愤怒", "气死", "讨厌", "烦人", "可恶", "烦死了", "恼火", "暴躁", "火大", "气炸了", "angry", "mad", "annoyed", "furious", "pissed", "hate"},
	"crying":      {"哭泣", "泪流", "大哭", "伤心欲绝", "泪目", "流泪", "哭死", "哭晕", "想哭", "泪崩", "cry", "crying", "tears", "sob", "weep"},
	"loving":      {"爱你", "喜欢", "爱", "亲爱的", "宝贝", "么么哒", "抱抱", "想你", "思念", "最爱", "亲亲", "喜欢你", "love", "like", "adore", "darling", "sweetie", "honey", "miss you", "heart"},
	"embarrassed": {"尴尬", "不好意思", "害羞", "脸红", "难为情", "社死", "丢脸", "出丑", "embarrassed", "awkward", "shy", "blush"},
	"surprised":   {"惊讶", "吃惊", "天啊", "哇塞", "哇", "居然", "竟然", "没想到", "出乎意料", "surprise", "wow", "omg", "oh my god", "amazing", "unbelievable"},
	"listen_song": {"听歌", "听音乐", "听首歌", "听一首歌", "放歌", "放音乐", "放首歌", "播放音乐", "来首歌", "来首音乐", "listening to music", "play music", "play a song"},
	"thinking":    {"思考", "考虑", "想一下", "琢磨", "沉思", "冥想", "想", "思考中", "在想", "think", "thinking", "consider", "ponder", "meditate"},
	"winking":     {"调皮", "眨眼", "你懂的", "坏笑", "邪恶", "奸笑", "使眼色", "wink", "teasing", "naughty", "mischievous"},
	"cool":        {"酷", "帅", "厉害", "棒极了", "真棒", "牛逼", "强", "优秀", "杰出", "出色", "完美", "cool", "awesome", "amazing", "great", "impressive", "perfect"},
	"relaxed":     {"放松", "舒服", "惬意", "悠闲", "轻松", "舒适", "安逸", "自在", "relax", "relaxed", "comfortable", "cozy", "chill", "peaceful"},
	"sing":        {"唱歌", "唱", "一首", "献上", "sing", "sing a song", "唱一首歌"},
	"kissy":       {"亲亲", "么么", "吻", "mua", "muah", "亲一下", "飞吻", "kiss", "xoxo", "hug", "smooch"},
	"confident":   {"自信", "肯定", "确定", "毫无疑问", "当然", "必须的", "确信", "坚信", "confident", "sure", "certain", "definitely", "positive"},
	"sleepy":      {"困", "睡觉", "晚安", "想睡", "好累", "疲惫", "疲倦", "困了", "想休息", "睡意", "sleep", "sleepy", "tired", "exhausted", "bedtime", "good night"},
	"silly":       {"傻", "笨", "呆", "憨", "蠢", "二", "憨憨", "傻乎乎", "呆萌", "silly", "stupid", "dumb", "foolish", "goofy", "ridiculous"},
	"confused":    {"疑惑", "不明白", "不懂", "困惑", "疑问", "为什么", "怎么回事", "啥意思", "不清楚", "confused", "puzzled", "doubt", "question", "what", "why", "how"},
}

var emotionPriority = []string{
	"laughing", "crying", "angry", "surprised", "listen_song", "loving", "happy", "funny", "cool",
	"sad", "embarrassed", "confused", "thinking", "winking", "relaxed", "sing", "kissy", "confident", "sleepy", "silly",
}

func containsAny(text string, values []string) bool {
	for _, value := range values {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}

// DetectEmotion mirrors the Python service's deterministic fallback analyzer.
func DetectEmotion(text string) string {
	original := text
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" {
		return "neutral"
	}
	for emotion, emoji := range EmotionEmoji {
		if strings.Contains(original, emoji) {
			return emotion
		}
	}

	hasExclamation := strings.ContainsAny(original, "!！")
	hasQuestion := strings.ContainsAny(original, "?？")
	hasEllipsis := strings.Contains(original, "...") || strings.Contains(original, "…")
	if containsAny(text, []string{"你真", "你好", "您真", "你真棒", "你好厉害", "你太强了", "你真好", "你真聪明", "you are", "you're", "you look", "you seem", "so smart", "so kind"}) {
		return "loving"
	}
	if containsAny(text, []string{"我真", "我最", "我太棒了", "我厉害", "我聪明", "我优秀", "i am", "i'm", "i feel", "so good", "so happy"}) {
		return "cool"
	}
	if containsAny(text, []string{"睡觉", "晚安", "睡了", "好梦", "休息了", "去睡了", "sleep", "good night", "bedtime", "go to bed"}) {
		return "sleepy"
	}
	if hasQuestion && !hasExclamation {
		return "thinking"
	}
	if hasExclamation && !hasQuestion {
		positive := append(append(append([]string{}, emotionKeywords["happy"]...), emotionKeywords["laughing"]...), emotionKeywords["cool"]...)
		if containsAny(text, positive) {
			return "laughing"
		}
		negative := append(append(append([]string{}, emotionKeywords["angry"]...), emotionKeywords["sad"]...), emotionKeywords["crying"]...)
		if containsAny(text, negative) {
			return "angry"
		}
		return "surprised"
	}
	if hasEllipsis {
		return "thinking"
	}

	scores := make(map[string]float64, len(EmotionEmoji))
	for emotion, keywords := range emotionKeywords {
		for _, keyword := range keywords {
			if strings.Contains(text, keyword) {
				scores[emotion]++
			}
			if len([]rune(text)) > 20 {
				scores[emotion] += float64(strings.Count(text, keyword)) * 0.5
			}
		}
	}
	maxScore := 0.0
	for _, score := range scores {
		if score > maxScore {
			maxScore = score
		}
	}
	if maxScore == 0 {
		return "happy"
	}
	for _, emotion := range emotionPriority {
		if scores[emotion] == maxScore {
			return emotion
		}
	}
	return "happy"
}
