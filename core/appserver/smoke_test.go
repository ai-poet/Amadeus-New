package appserver

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/opus"
	"github.com/ai-poet/amadeus-system-new/core/providers/tts/qwenaudio"
	"github.com/ai-poet/amadeus-system-new/web"
)

// TestSmokeLiveVoiceRoundTrip runs an end-to-end realtime voice turn through
// the local HTTP/WS appserver, cgo Opus codec, Qwen Realtime Omni, Qwen-MT,
// and CosyVoice TTS. Set AMADEUS_SMOKE_CONFIG=/path/to/config.json to enable.
func TestSmokeLiveVoiceRoundTrip(t *testing.T) {
	cfgPath := strings.TrimSpace(os.Getenv("AMADEUS_SMOKE_CONFIG"))
	if cfgPath == "" {
		t.Skip("set AMADEUS_SMOKE_CONFIG to run live Qwen voice smoke test")
	}

	provider := config.LocalConfigProvider{Path: cfgPath}
	uCfg, err := provider.GetUserConfigWithContext(t.Context(), config.UserConfigRequest{})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	// Generate a short spoken Chinese utterance via CosyVoice so Omni server_vad
	// hears real speech without relying on a pre-existing WAV fixture.
	speech16k := synthesizeChineseUtterance16k(t, uCfg, "你好，红莉栖，今天过得怎么样？")
	t.Logf("synthesized input speech: %d samples (%.2fs @ 16kHz)", len(speech16k), float64(len(speech16k))/16000.0)

	distFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	srv, err := Start(ctx, Options{
		ConfigProvider: provider,
		WebFS:          distFS,
	})
	if err != nil {
		t.Fatalf("appserver.Start: %v", err)
	}
	defer srv.Close()
	t.Logf("appserver listening at %s", srv.URL)

	// Verify embedded SPA + HTTP API work on the live server.
	for _, path := range []string{"/", "/sprites/manifest.json", "/sprites-hd/variants.v1.json", "/xiaozhi/agent/list", "/xiaozhi/device/list", "/xiaozhi/api/skin-config"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d, want 200", path, resp.StatusCode)
		}
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/xiaozhi/v1?device-id=02:41:4D:41:44:01&client-id=smoke&agent-id=local&protocol-version=1"
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial: %v", err)
	}
	defer conn.Close()

	// 1. Hello handshake
	if err := conn.WriteJSON(map[string]any{
		"type":         "hello",
		"device_id":    localDeviceMAC,
		"client_type":  "app",
		"transport":    "websocket",
		"version":      1,
		"session_id":   "",
		"agent_id":     "local",
		"listen_mode":  "realtime",
		"features":     map[string]bool{"mcp": true},
		"audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60},
	}); err != nil {
		t.Fatal(err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	var hello map[string]any
	if err := conn.ReadJSON(&hello); err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if hello["type"] != "hello" {
		t.Fatalf("expected hello, got %+v", hello)
	}
	t.Logf("WS hello OK: session_id=%v", hello["session_id"])

	// 2. listen:start + stream 60ms Opus frames + trailing silence for server_vad
	if err := conn.WriteJSON(map[string]any{
		"type":  "listen",
		"state": "start",
		"mode":  "realtime",
	}); err != nil {
		t.Fatal(err)
	}

	enc, err := opus.NewEncoder(16000, opus.ApplicationVOIP)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()

	sendErr := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(60 * time.Millisecond)
		defer ticker.Stop()

		frame := make([]int16, 960)
		// Stream speech frames followed by 35 frames (2.1s) of silence.
		totalFrames := (len(speech16k)+959)/960 + 35
		for i := range totalFrames {
			clear(frame)
			start := i * 960
			if start < len(speech16k) {
				copy(frame, speech16k[start:])
			}
			pkt, err := enc.Encode(frame)
			if err != nil {
				sendErr <- err
				return
			}
			select {
			case <-ctx.Done():
				sendErr <- ctx.Err()
				return
			case <-ticker.C:
			}
			if err := conn.WriteMessage(websocket.BinaryMessage, pkt); err != nil {
				sendErr <- err
				return
			}
		}
		sendErr <- nil
	}()

	// 3. Receive stt, llm (emotion+text), tts, and binary Opus audio frames
	dec, err := opus.NewDecoder(16000)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()

	var (
		sttText      string
		llmText      string
		emotion      string
		sentences    []string
		gotTTSStart  bool
		gotTTSStop   bool
		audioFrames  int
		totalSamples int
		energySum    float64
	)

	deadline := time.Now().Add(75 * time.Second)
	for !(gotTTSStop && sttText != "") {
		_ = conn.SetReadDeadline(deadline)
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read downlink (stt=%q llm=%q emotion=%q ttsStart=%v ttsStop=%v audioFrames=%d): %v",
				sttText, llmText, emotion, gotTTSStart, gotTTSStop, audioFrames, err)
		}
		if mt == websocket.BinaryMessage {
			pcm, err := dec.Decode(data)
			if err != nil {
				t.Fatalf("decode downlink opus: %v", err)
			}
			audioFrames++
			totalSamples += len(pcm)
			for _, s := range pcm {
				v := float64(s)
				energySum += v * v
			}
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal(data, &msg); err != nil {
			t.Fatalf("decode json: %v", err)
		}
		switch msg["type"] {
		case "stt":
			sttText, _ = msg["text"].(string)
			t.Logf("[STT] %s", sttText)
		case "llm":
			if e, ok := msg["emotion"].(string); ok && e != "" {
				emotion = e
			}
			if txt, ok := msg["text"].(string); ok && txt != "" {
				llmText = txt
				t.Logf("[LLM] emotion=%s text=%s", emotion, llmText)
			} else {
				t.Logf("[LLM] emotion=%s", emotion)
			}
		case "tts":
			state, _ := msg["state"].(string)
			switch state {
			case "start":
				gotTTSStart = true
			case "sentence_start":
				if txt, _ := msg["text"].(string); txt != "" {
					sentences = append(sentences, txt)
					t.Logf("[TTS sentence] %s", txt)
				}
			case "stop":
				gotTTSStop = true
			}
		case "error":
			t.Fatalf("server error: %+v", msg)
		}
	}

	if err := <-sendErr; err != nil {
		t.Fatalf("uplink send error: %v", err)
	}

	rms := 0.0
	if totalSamples > 0 {
		rms = math.Sqrt(energySum / float64(totalSamples))
	}
	t.Logf("[SMOKE SUMMARY] stt=%q emotion=%q sentences=%d audioFrames=%d samples=%d (%.2fs) rms=%.1f",
		sttText, emotion, len(sentences), audioFrames, totalSamples, float64(totalSamples)/16000.0, rms)

	if sttText == "" || llmText == "" || emotion == "" || !gotTTSStart || !gotTTSStop || audioFrames == 0 || rms < 50 {
		t.Fatalf("incomplete smoke turn: stt=%q llm=%q emotion=%q ttsStart=%v ttsStop=%v frames=%d rms=%.1f",
			sttText, llmText, emotion, gotTTSStart, gotTTSStop, audioFrames, rms)
	}

	_ = conn.WriteJSON(map[string]any{"type": "goodbye"})
}

func synthesizeChineseUtterance16k(t *testing.T, uCfg config.UConfig, text string) []int16 {
	t.Helper()
	ttsCfg := make(map[string]any, len(uCfg.Tts.Config))
	for k, v := range uCfg.Tts.Config {
		ttsCfg[k] = v
	}
	// Keep the configured workspace voice so CosyVoice accepts the synthesis call.
	ttsCfg["language_hints"] = []string{"zh"}
	ttsCfg["sample_rate"] = 24000
	ttsCfg["format"] = "pcm"

	synth := qwenaudio.NewQwenAudioTTSProvider(ttsCfg)
	in := make(chan string, 1)
	in <- text
	close(in)

	var pcm24kBytes []byte
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	if err := synth.Synthesize(ctx, in, func(chunk []byte) error {
		pcm24kBytes = append(pcm24kBytes, chunk...)
		return nil
	}); err != nil {
		t.Fatalf("synthesize smoke input: %v", err)
	}
	if len(pcm24kBytes) < 4800 {
		t.Fatalf("synthesized input too short: %d bytes", len(pcm24kBytes))
	}
	// Downsample 24 kHz -> 16 kHz via linear interpolation.
	inSamples := opus.PCM16LEToInt16(pcm24kBytes)
	outLen := int(float64(len(inSamples)) * 16000.0 / 24000.0)
	out := make([]int16, outLen)
	for i := range outLen {
		pos := float64(i) * 24000.0 / 16000.0
		idx := int(pos)
		if idx+1 >= len(inSamples) {
			out[i] = inSamples[len(inSamples)-1]
			continue
		}
		frac := pos - float64(idx)
		v := float64(inSamples[idx])*(1-frac) + float64(inSamples[idx+1])*frac
		out[i] = clampInt16(math.Round(v))
	}
	return out
}
