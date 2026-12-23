package session

import "testing"

func TestParseEmotionAnalysisOutput(t *testing.T) {
	tests := map[string]string{
		`{"emotion":"happy"}`:                      "happy",
		"```json\n{\"emotion\":\"confused\"}\n```": "confused",
		"surprised":             "surprised",
		`{"emotion":"invalid"}`: "",
		"":                      "",
	}
	for input, want := range tests {
		if got := parseEmotionAnalysisOutput(input); got != want {
			t.Errorf("parseEmotionAnalysisOutput(%q)=%q, want %q", input, got, want)
		}
	}
}
