package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeVoiceAPI emulates DashScope voice-enrollment: list_voice / query_voice /
// delete_voice only resolve the full "{target_model}-{prefix}-{unique}" id;
// anything else (including the bare tail) is answered 400
// BadRequest.ResourceNotExist, exactly like the real service.
func fakeVoiceAPI(t *testing.T) *httptest.Server {
	t.Helper()
	const fullID = "qwen-audio-3.1-tts-plus-r3voice-fd09e00246b74c3281ffa6853f58de50"
	var mu sync.Mutex
	voices := map[string]string{fullID: "OK"}
	var actions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		in, _ := body["input"].(map[string]any)
		action, _ := in["action"].(string)
		id, _ := in["voice_id"].(string)
		prefix, _ := in["prefix"].(string)
		mu.Lock()
		actions = append(actions, action)
		_, known := voices[id]
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer sk-test-voice" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"InvalidApiKey","message":"Invalid API-key provided."}`))
			return
		}
		switch action {
		case "list_voice":
			mu.Lock()
			var items []string
			for vid, st := range voices {
				if prefix != "" && !strings.Contains(vid, "-"+prefix+"-") {
					continue
				}
				items = append(items, `{"voice_id":"`+vid+`","target_model":"qwen-audio-3.1-tts-plus","status":"`+st+`"}`)
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"output":{"voice_list":[` + strings.Join(items, ",") + `]},"request_id":"r"}`))
		case "delete_voice":
			if !known {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"BadRequest.ResourceNotExist","message":"The Required resource not exist","output":{},"usage":{"count":1},"request_id":"r"}`))
				return
			}
			mu.Lock()
			delete(voices, id)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"output":{},"request_id":"r"}`))
		case "query_voice":
			mu.Lock()
			status, ok := voices[id]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"BadRequest.ResourceNotExist","message":"The Required resource not exist","output":{},"usage":{"count":1},"request_id":"r"}`))
				return
			}
			_, _ = w.Write([]byte(`{"output":{"voice_id":"` + id + `","status":"` + status + `"},"request_id":"r"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestVoiceListAndShortIDQuery(t *testing.T) {
	srv := fakeVoiceAPI(t)
	var out, errBuf bytes.Buffer
	if err := runVoice(context.Background(), []string{"-api-key", "sk-test-voice", "-base-url", srv.URL, "-action", "list", "-prefix", "r3voice"}, &out, &errBuf); err != nil {
		t.Fatalf("list: %v (stderr %s)", err, errBuf.String())
	}
	if !strings.Contains(out.String(), "qwen-audio-3.1-tts-plus-r3voice-fd09e00246b74c3281ffa6853f58de50") || !strings.Contains(out.String(), "OK") {
		t.Fatalf("list output = %q", out.String())
	}
	// The short tail id is completed to the full id before query_voice.
	out.Reset()
	if err := runVoice(context.Background(), []string{"-api-key", "sk-test-voice", "-base-url", srv.URL, "-action", "query", "-voice-id", "r3voice-fd09e00246b74c3281ffa6853f58de50"}, &out, &errBuf); err != nil {
		t.Fatalf("query: %v", err)
	}
	if !strings.Contains(out.String(), "qwen-audio-3.1-tts-plus-r3voice-fd09e00246b74c3281ffa6853f58de50\tOK") {
		t.Fatalf("query output = %q", out.String())
	}
}

func TestVoiceDeleteShortIDResolvesFullIDAndVerifies(t *testing.T) {
	srv := fakeVoiceAPI(t)
	var out, errBuf bytes.Buffer
	const short = "r3voice-fd09e00246b74c3281ffa6853f58de50"
	if err := runVoice(context.Background(), []string{"-api-key", "sk-test-voice", "-base-url", srv.URL, "-action", "delete", "-voice-id", short}, &out, &errBuf); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !strings.Contains(out.String(), "deleted: qwen-audio-3.1-tts-plus-"+short) {
		t.Fatalf("delete output = %q", out.String())
	}
	// Deleting again reports "already gone" instead of failing.
	out.Reset()
	if err := runVoice(context.Background(), []string{"-api-key", "sk-test-voice", "-base-url", srv.URL, "-action", "delete", "-voice-id", short}, &out, &errBuf); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if !strings.Contains(out.String(), "already gone") {
		t.Fatalf("second delete output = %q", out.String())
	}
	// Missing key and unknown action are usage errors.
	if err := runVoice(context.Background(), []string{"-api-key", "", "-action", "list"}, io.Discard, io.Discard); err == nil {
		t.Fatal("missing key must fail")
	}
	if err := runVoice(context.Background(), []string{"-api-key", "k", "-action", "nope"}, io.Discard, io.Discard); err == nil {
		t.Fatal("unknown action must fail")
	}
}

func TestShortTailPrefix(t *testing.T) {
	cases := map[string]string{
		"r3voice-fd09e00246b74c3281ffa6853f58de50":                         "r3voice",
		"qwen-audio-3.1-tts-plus-r3voice-fd09e00246b74c3281ffa6853f58de50": "",
		"cosyvoice-v3.5-plus-r3voice-abc":                                  "",
		"r3voice":                                                          "",
		"":                                                                 "",
	}
	for in, want := range cases {
		if got := shortTailPrefix(in); got != want {
			t.Errorf("shortTailPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}
