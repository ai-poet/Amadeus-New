package qwenaudio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/providers/tts/ttserr"
)

func generateSinePCM16(sampleRate int, durationSec float64, freq float64) []byte {
	numSamples := int(float64(sampleRate) * durationSec)
	buf := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		sample := int16(12000 * math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate)))
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(sample))
	}
	return buf
}

func TestNewQwenAudioTTSProviderDefaultsAndRegions(t *testing.T) {
	p := NewQwenAudioTTSProvider(map[string]interface{}{
		"access_token": "sk-test-token",
	})
	if !p.IsValid() {
		t.Fatal("expected valid provider")
	}
	if p.WSURL != DefaultWSURLBeijing {
		t.Fatalf("WSURL = %q, want %q", p.WSURL, DefaultWSURLBeijing)
	}
	if p.Model != DefaultModel {
		t.Fatalf("Model = %q, want %q", p.Model, DefaultModel)
	}
	if p.Voice != DefaultVoice {
		t.Fatalf("Voice = %q, want %q", p.Voice, DefaultVoice)
	}
	if p.Format != "pcm" || p.SampleRate != 24000 {
		t.Fatalf("Format=%q SampleRate=%d", p.Format, p.SampleRate)
	}
	if len(p.LanguageHints) != 1 || p.LanguageHints[0] != "zh" {
		t.Fatalf("LanguageHints = %v, want [zh]", p.LanguageHints)
	}

	sg := NewQwenAudioTTSProvider(map[string]interface{}{
		"api_key":        "sk-sg",
		"region":         "singapore",
		"language_hints": []interface{}{"en", "zh-sh"},
	})
	if sg.WSURL != DefaultWSURLSingapore {
		t.Fatalf("SG WSURL = %q, want %q", sg.WSURL, DefaultWSURLSingapore)
	}
	if len(sg.LanguageHints) != 2 || sg.LanguageHints[0] != "en" || sg.LanguageHints[1] != "zh-sh" {
		t.Fatalf("SG LanguageHints = %v", sg.LanguageHints)
	}
}

func TestStreamingSynthesizeSendsMultipleContinueTasks(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}

	errCh := make(chan string, 10)
	var mu sync.Mutex
	var receivedTexts []string
	finishReceived := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-qwen-duplex" {
			errCh <- "bad auth header: " + got
			return
		}
		if got := r.Header.Get("X-DashScope-WorkSpace"); got != "ws-duplex-01" {
			errCh <- "bad workspace header: " + got
			return
		}

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			errCh <- "upgrade failed: " + err.Error()
			return
		}
		defer conn.Close()

		var runMsg map[string]any
		if err := conn.ReadJSON(&runMsg); err != nil {
			errCh <- "read run-task failed: " + err.Error()
			return
		}
		header, _ := runMsg["header"].(map[string]any)
		payload, _ := runMsg["payload"].(map[string]any)
		params, _ := payload["parameters"].(map[string]any)

		taskID, _ := header["task_id"].(string)
		if header["action"] != "run-task" || header["streaming"] != "duplex" || taskID == "" {
			errCh <- "invalid run-task header"
			return
		}
		if payload["task_group"] != "audio" || payload["task"] != "tts" || payload["function"] != "SpeechSynthesizer" {
			errCh <- "invalid run-task payload task fields"
			return
		}
		if payload["model"] != "qwen-audio-3.1-tts-plus" {
			errCh <- "unexpected model"
			return
		}
		if params["text_type"] != "PlainText" || params["voice"] != "longanhuan_v3.1" || params["format"] != "pcm" {
			errCh <- "unexpected core parameters"
			return
		}
		if sr, _ := params["sample_rate"].(float64); int(sr) != 24000 {
			errCh <- "unexpected sample_rate"
			return
		}
		if _, hasSSML := params["enable_ssml"]; hasSSML {
			errCh <- "enable_ssml should not be set"
			return
		}

		_ = conn.WriteJSON(map[string]any{
			"header": map[string]any{"task_id": taskID, "event": "task-started"},
		})

		sentenceIdx := 0
		for {
			var cmd map[string]any
			if err := conn.ReadJSON(&cmd); err != nil {
				errCh <- "read command failed: " + err.Error()
				return
			}
			cHeader, _ := cmd["header"].(map[string]any)
			cPayload, _ := cmd["payload"].(map[string]any)
			action, _ := cHeader["action"].(string)

			if cHeader["task_id"] != taskID || cHeader["streaming"] != "duplex" {
				errCh <- "invalid command header for action=" + action
				return
			}

			switch action {
			case "continue-task":
				cInput, _ := cPayload["input"].(map[string]any)
				text, _ := cInput["text"].(string)
				mu.Lock()
				receivedTexts = append(receivedTexts, text)
				mu.Unlock()

				_ = conn.WriteJSON(map[string]any{
					"header": map[string]any{"task_id": taskID, "event": "result-generated"},
					"payload": map[string]any{
						"output": map[string]any{
							"type":          "sentence-begin",
							"original_text": text,
							"sentence":      map[string]any{"index": sentenceIdx},
						},
					},
				})
				_ = conn.WriteJSON(map[string]any{
					"header": map[string]any{"task_id": taskID, "event": "result-generated"},
					"payload": map[string]any{
						"output": map[string]any{
							"type":          "sentence-synthesis",
							"original_text": text,
							"sentence":      map[string]any{"index": sentenceIdx},
						},
					},
				})
				// 每句 0.12s 24kHz 16-bit PCM = 5760 字节
				pcm := generateSinePCM16(24000, 0.12, 440+float64(sentenceIdx)*110)
				_ = conn.WriteMessage(websocket.BinaryMessage, pcm)
				_ = conn.WriteJSON(map[string]any{
					"header": map[string]any{"task_id": taskID, "event": "result-generated"},
					"payload": map[string]any{
						"output": map[string]any{
							"type":          "sentence-end",
							"original_text": text,
							"sentence":      map[string]any{"index": sentenceIdx},
						},
						"usage": map[string]any{"characters": len([]rune(text))},
					},
				})
				sentenceIdx++
			case "finish-task":
				mu.Lock()
				finishReceived = true
				mu.Unlock()
				_ = conn.WriteJSON(map[string]any{
					"header": map[string]any{"task_id": taskID, "event": "task-finished"},
				})
				return
			default:
				errCh <- "unexpected action: " + action
				return
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	p := NewQwenAudioTTSProvider(map[string]interface{}{
		"api_key":   "sk-qwen-duplex",
		"workspace": "ws-duplex-01",
		"ws_url":    wsURL,
		"model":     "qwen-audio-3.1-tts-plus",
		"voice":     "longanhuan_v3.1",
	})

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	textChan := make(chan string, 4)
	frames := make(chan []byte, 2)
	var output []string
	done := make(chan error, 1)
	go func() {
		done <- p.SynthesizeWithSentenceEnd(ctx, textChan, func(frame []byte) error {
			output = append(output, "pcm")
			frames <- frame
			return nil
		}, func(text string) error {
			output = append(output, text)
			return nil
		})
	}()
	textChan <- "第一句。"
	textChan <- "   "
	// The first PCM frame must be available before finish-task.
	select {
	case frame := <-frames:
		if !bytes.Equal(frame, generateSinePCM16(24000, 0.12, 440)) {
			t.Fatal("first PCM frame changed")
		}
	case err := <-done:
		t.Fatalf("premature end of task: %v", err)
	case msg := <-errCh:
		t.Fatal(msg)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	textChan <- "第二句。"
	close(textChan)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(frames) != 1 || !bytes.Equal(<-frames, generateSinePCM16(24000, 0.12, 550)) {
		t.Fatal("missing or corrupted second frame")
	}
	if !slices.Equal(output, []string{"pcm", "第一句。", "pcm", "第二句。"}) {
		t.Fatalf("sentence boundaries out of order: %q", output)
	}
	select {
	case msg := <-errCh:
		t.Fatalf("server assertion failed: %s", msg)
	default:
	}

	mu.Lock()
	gotTexts := append([]string(nil), receivedTexts...)
	gotFinish := finishReceived
	mu.Unlock()

	if len(gotTexts) != 2 || gotTexts[0] != "第一句。" || gotTexts[1] != "第二句。" {
		t.Fatalf("continue-task texts = %v, want [第一句。 第二句。]", gotTexts)
	}
	if !gotFinish {
		t.Fatal("expected server to receive finish-task")
	}
}

func testProvider(t *testing.T, serve func(*websocket.Conn)) *QwenAudioTTSProvider {
	t.Helper()
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		var cmd wsCommand
		if err := conn.ReadJSON(&cmd); err != nil {
			t.Error(err)
			return
		}
		serve(conn)
	}))
	t.Cleanup(srv.Close)
	return NewQwenAudioTTSProvider(map[string]any{"api_key": "fake-secret", "ws_url": "ws" + strings.TrimPrefix(srv.URL, "http")})
}

func TestStreamingSynthesizeSilentInputDoesNotDial(t *testing.T) {
	p := testProvider(t, func(*websocket.Conn) { t.Error("silent input started a task") })
	for _, inputs := range [][]string{nil, {"", "  \t", "...", "-", "？！", "🤷🏽‍♀️", "1️⃣"}} {
		text := make(chan string, len(inputs))
		for _, input := range inputs {
			text <- input
		}
		close(text)
		if err := p.Synthesize(t.Context(), text, func([]byte) error {
			t.Error("silent input emitted audio")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStreamingSynthesizeTaskFailed(t *testing.T) {
	for _, event := range []string{"task-failed", "task-finished"} {
		t.Run(event, func(t *testing.T) {
			p := testProvider(t, func(conn *websocket.Conn) {
				_ = conn.WriteJSON(map[string]any{"header": map[string]string{"event": "task-started"}})
				var cmd wsCommand
				if err := conn.ReadJSON(&cmd); err != nil || cmd.Header.Action != "continue-task" {
					t.Errorf("missing synthesis input: %v", err)
					return
				}
				_ = conn.WriteJSON(map[string]any{"header": map[string]string{"event": event, "error_code": "BadVoice", "error_message": "fake-secret"}})
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			text := make(chan string, 1)
			text <- "你好"
			err := p.Synthesize(ctx, text, func([]byte) error { return nil })
			failure, ok := ttserr.As(err)
			if !ok || failure.Model != DefaultModel || strings.Contains(err.Error(), "fake-secret") {
				t.Fatalf("bad synthesis error: %v", err)
			}
			if event == "task-failed" && !strings.Contains(failure.Body, "BadVoice") {
				t.Fatalf("missing failure reason: %v", err)
			}
			if event == "task-finished" && !strings.Contains(failure.Body, "PCM16") {
				t.Fatalf("didn't reject empty task: %v", err)
			}
		})
	}
}

func TestStreamingSynthesizeCancelOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p := testProvider(t, func(conn *websocket.Conn) {
		_ = conn.WriteJSON(map[string]any{"header": map[string]string{"event": "task-started"}})
		cancel()
		_, _, _ = conn.ReadMessage()
	})
	text := make(chan string, 1)
	text <- "你好"
	err := p.Synthesize(ctx, text, func([]byte) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Synthesize = %v, want context.Canceled", err)
	}
}
