package openaitts

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenAITTSSynthesizeStreamsEvenPCM(t *testing.T) {
	pcm := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	var gotURL, gotAuth string
	p := &Provider{
		BaseURL: "https://api.example.com/v1",
		APIKey:  "sk-tts-secret",
		Model:   "gpt-4o-mini-tts",
		Voice:   "alloy",
		HTTPClient: &http.Client{
			Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				gotURL = r.URL.String()
				gotAuth = r.Header.Get("Authorization")
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(pcm)),
				}, nil
			}),
		},
	}

	ch := make(chan string, 2)
	ch <- "你好，冈部。"
	close(ch)

	var out bytes.Buffer
	var ended []string
	err := p.SynthesizeWithSentenceEnd(t.Context(), ch, func(b []byte) error {
		if len(b)%2 != 0 {
			t.Fatalf("odd PCM chunk: %d bytes", len(b))
		}
		out.Write(b)
		return nil
	}, func(s string) error {
		ended = append(ended, s)
		return nil
	})
	if err != nil {
		t.Fatalf("SynthesizeWithSentenceEnd: %v", err)
	}
	if gotURL != "https://api.example.com/v1/audio/speech" || gotAuth != "Bearer sk-tts-secret" {
		t.Fatalf("url=%q auth=%q", gotURL, gotAuth)
	}
	if !bytes.Equal(out.Bytes(), pcm) {
		t.Fatalf("pcm mismatch: got %v want %v", out.Bytes(), pcm)
	}
	if len(ended) != 1 || ended[0] != "你好，冈部。" {
		t.Fatalf("ended = %v", ended)
	}

	// Ensure errors redact the API key.
	p.HTTPClient = &http.Client{
		Transport: rtFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Body:       io.NopCloser(strings.NewReader("bad key sk-tts-secret")),
			}, nil
		}),
	}
	ch2 := make(chan string, 1)
	ch2 <- "测试"
	close(ch2)
	err = p.Synthesize(t.Context(), ch2, func([]byte) error { return nil })
	if err == nil || strings.Contains(err.Error(), "sk-tts-secret") {
		t.Fatalf("expected redacted error, got: %v", err)
	}
}
