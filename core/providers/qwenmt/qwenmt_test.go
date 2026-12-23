package qwenmt

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestTranslateQwenMT(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fake-key" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("bad request headers")
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		want := map[string]any{
			"model":               "qwen-mt-flash",
			"messages":            []any{map[string]any{"role": "user", "content": "你好"}},
			"translation_options": map[string]any{"source_lang": "auto", "target_lang": "ja"},
		}
		if !reflect.DeepEqual(request, want) {
			t.Errorf("unexpected request: %+v", request)
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":" こんにちは "}}]}`)
	}))
	defer srv.Close()
	c := Client{URL: srv.URL, Model: "qwen-mt-flash", APIKey: "fake-key"}
	if got, err := c.Translate(t.Context(), "你好", "ja"); err != nil || got != "こんにちは" {
		t.Fatalf("Translate: %q, %v", got, err)
	}
}

func TestTranslateRejectsProviderErrors(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
	}{
		{401, "fake-secret"}, {200, "{"}, {200, "{}"}, {200, `{"choices":[{"message":{"content":" "}}]}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			_, _ = io.WriteString(w, tc.body)
		}))
		c := Client{URL: srv.URL, APIKey: "fake-secret"}
		_, err := c.Translate(t.Context(), "hello", "ja")
		srv.Close()
		if err == nil || strings.Contains(err.Error(), "fake-secret") {
			t.Fatal("missing or unsafe error")
		}
	}
}
