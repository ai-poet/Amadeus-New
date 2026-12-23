package textutil

import "testing"

func TestDetectEmotionMatchesPythonFallback(t *testing.T) {
	tests := map[string]string{
		"": "neutral", "没有明显关键词": "happy", "你真聪明": "loving", "我太棒了": "cool",
		"晚安，好梦": "sleepy", "这是为什么？": "thinking", "太好了！": "laughing",
		"这也太离谱了！": "surprised", "我好生气！": "laughing", "让我想想...": "thinking",
		"播放音乐": "listen_song", "有点尴尬": "embarrassed", "😉": "winking",
		"I feel great today": "cool",
	}
	for input, want := range tests {
		if got := DetectEmotion(input); got != want {
			t.Errorf("DetectEmotion(%q)=%q, want %q", input, got, want)
		}
	}
}

func TestEmotionNamesMatchProtocol(t *testing.T) {
	if got := DetectEmotion("真让人惊讶"); got != "surprised" {
		t.Fatalf("expected surprised, got %q", got)
	}
	if got := DetectEmotion("调皮地眨眼"); got != "winking" {
		t.Fatalf("expected winking, got %q", got)
	}
}
