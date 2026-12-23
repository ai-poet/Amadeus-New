package sentence

import (
	"strings"
	"testing"
)

func TestExtractSmartSentencesKeepsTimeTogether(t *testing.T) {
	text := "根据系统时间，现在是2026年3月20日 星期五 02:37:04。"

	sentences, remaining := ExtractSmartSentences(text, 2, 100, false)

	if remaining != "" {
		t.Fatalf("expected no remaining text, got %q", remaining)
	}
	if len(sentences) != 1 {
		t.Fatalf("expected 1 sentence, got %d: %#v", len(sentences), sentences)
	}
	want := "根据系统时间，现在是2026年3月20日 星期五 02:37:04"
	if sentences[0] != want {
		t.Fatalf("expected time colons to stay intact with only the boundary period trimmed, got %q", sentences[0])
	}
}

func TestContainsSentenceSeparatorIgnoresStreamingTimeColon(t *testing.T) {
	if ContainsSentenceSeparator("现在是2026年3月20日 星期五 02:", false) {
		t.Fatal("expected trailing time colon not to trigger sentence split")
	}

	if !ContainsSentenceSeparator("现在是2026年3月20日 星期五 02:37:04。", false) {
		t.Fatal("expected final period to trigger sentence split")
	}
}

func TestExtractSmartSentencesWithDisplayPreservesMarkdown(t *testing.T) {
	text := "### 世界线收束\n1. 绝对不许再叫我克里斯蒂娜\n2. 我的专长是脑科学\n3. 别把冈部那个笨蛋的话当真\n```python\ndef steins_gate():\n    print(\"El Psy Kongroo\")\n    return \"世界线收束\"\n```\n\n满意了吗？"

	sentences, remaining := ExtractSmartSentencesWithDisplay(text, 2, 100, false)
	if len(sentences) == 0 {
		t.Fatal("expected markdown text to produce sentences")
	}

	var display strings.Builder
	for _, sentence := range sentences {
		if strings.TrimSpace(sentence.Text) == "" {
			t.Fatalf("sentence Text must not be empty: %+v", sentence)
		}
		display.WriteString(sentence.Display)
	}
	display.WriteString(remaining)
	if got := display.String(); got != text {
		t.Fatalf("display+remaining must restore raw markdown:\ngot =%q\nwant=%q", got, text)
	}

	joined := display.String()
	for _, token := range []string{"### 世界线收束", "\n", "1. ", "2. ", "3. ", "```python", "def steins_gate():"} {
		if !strings.Contains(joined, token) {
			t.Fatalf("raw markdown lost token %q: %q", token, joined)
		}
	}
}
