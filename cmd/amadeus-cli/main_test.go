package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/session"
)

func TestRunDoesNotTruncateInputsOnError(t *testing.T) {
	dir := t.TempDir()
	wav := filepath.Join(dir, "input.wav")
	cfg := filepath.Join(dir, "config.json")
	previous := filepath.Join(dir, "out.pcm")
	files := map[string][]byte{wav: testWAV([]byte{1, 2}), cfg: []byte("invalid JSON"), previous: []byte("old audio")}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range files {
		err := run(t.Context(), []string{"-config", cfg, "-audio", wav, "-out", path}, io.Discard, io.Discard)
		if err == nil {
			t.Fatal("expected config or output failure")
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%s modified: %v", path, err)
		}
	}
}

func TestRunTwoTurns(t *testing.T) {
	// A non-silent short read needs zero-padding to a complete 60 ms frame.
	input := []byte{1, 2, 3, 4}
	var connections, voices atomic.Int32
	upgrader := websocket.Upgrader{}
	mux := http.NewServeMux()
	mux.HandleFunc("/realtime", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		connections.Add(1)
		_ = conn.WriteJSON(omni.SessionEvent{Type: omni.EventSessionCreated})
		id := ""
		for {
			var event omni.InputAudioBufferAppendEvent
			if err := conn.ReadJSON(&event); err != nil {
				return
			}
			switch event.Type {
			case omni.EventSessionUpdate:
				_ = conn.WriteJSON(omni.SessionEvent{Type: omni.EventSessionUpdated})
			case omni.EventInputAudioBufferAppend:
				pcm, err := base64.StdEncoding.DecodeString(event.Audio)
				if err != nil || len(pcm) != session.InputFrameBytes {
					t.Errorf("invalid PCM: %v, %d bytes", err, len(pcm))
					return
				}
				if bytes.Equal(pcm, make([]byte, len(pcm))) {
					continue
				}
				if !bytes.Equal(pcm[:4], input) || !bytes.Equal(pcm[4:], make([]byte, len(pcm)-4)) {
					t.Error("incorrect WAV padding")
					return
				}
				id = fmt.Sprintf("voice-%d", voices.Add(1))
				_ = conn.WriteJSON(omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: id})
				_ = conn.WriteJSON(omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: id})
			case omni.EventResponseCreate:
				_ = conn.WriteJSON(omni.InputTranscriptEvent{Type: omni.EventInputTranscriptCompleted, ItemID: id, Transcript: "你好"})
				_ = conn.WriteJSON(omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: id}})
				_ = conn.WriteJSON(omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: id, Delta: "收到。"})
				_ = conn.WriteJSON(omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: id, Status: "completed"}})
			default:
				t.Errorf("unexpected realtime event: %s", event.Type)
				return
			}
		}
	})
	mux.HandleFunc("/translate", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"了解です。"}}]}`)
	})
	mux.HandleFunc("/tts", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		for {
			var command struct {
				Header  struct{ Action string }
				Payload struct{ Input map[string]string }
			}
			if err := conn.ReadJSON(&command); err != nil {
				return
			}
			switch command.Header.Action {
			case "run-task":
				_ = conn.WriteJSON(map[string]any{"header": map[string]string{"event": "task-started"}})
			case "continue-task":
				if got := command.Payload.Input["text"]; got != "了解です。" {
					t.Errorf("TTS got %q", got)
				}
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte{10, 20})
			case "finish-task":
				_ = conn.WriteJSON(map[string]any{"header": map[string]string{"event": "task-finished"}})
				return
			}
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ws := "ws" + strings.TrimPrefix(srv.URL, "http")
	profile := config.File{
		APIKey: "fake", Role: config.Role{SystemPrompt: "本地测试"},
		Qwen: config.Qwen{RealtimeURL: ws + "/realtime", TranslateURL: srv.URL + "/translate", TTSInferenceURL: ws + "/tts"},
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg, wav, out := filepath.Join(dir, "config.json"), filepath.Join(dir, "input.wav"), filepath.Join(dir, "out.pcm")
	if err := os.WriteFile(cfg, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wav, testWAV(input), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var stdout bytes.Buffer
	if err := run(ctx, []string{"-config", cfg, "-audio", wav, "-turns", "2", "-out", out}, &stdout, io.Discard); err != nil {
		t.Fatalf("run: %v\n%s", err, stdout.String())
	}
	if connections.Load() != 1 || voices.Load() != 2 || strings.Count(stdout.String(), "[USER] 你好\n[AI] 收到。\n") != 2 ||
		!strings.Contains(stdout.String(), "[DONE] 2 turn(s)") {
		t.Fatalf("unexpected conversation: %s", stdout.String())
	}
	if got, err := os.ReadFile(out); err != nil || !bytes.Equal(got, []byte{10, 20, 10, 20}) {
		t.Fatalf("output = %x, err=%v", got, err)
	}
}
