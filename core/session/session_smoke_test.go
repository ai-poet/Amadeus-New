package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

// Exercise the public Start path with the real config reader and a loopback
// Qwen endpoint. Even an unexpected provider call stays on loopback.
func startLocalTestSession(t *testing.T, output transport.ServerTransport, options Options) (*ChatSession, *fakeRealtimeUpstream, *websocket.Conn, omni.SessionConfig) {
	t.Helper()
	return startLocalWithHistory(t, output, options, "")
}

func startLocalWithHistory(t *testing.T, output transport.ServerTransport, options Options, historyPath string) (*ChatSession, *fakeRealtimeUpstream, *websocket.Conn, omni.SessionConfig) {
	t.Helper()
	up := newFakeRealtimeUpstream(t)
	profile := config.File{
		APIKey: "fake", HistoryPath: historyPath,
		Role: config.Role{SystemPrompt: "本地测试角色", UserName: "小林"},
		Qwen: config.Qwen{
			RealtimeURL:     up.url() + "/api-ws/v1/realtime",
			TTSInferenceURL: up.url() + "/inference", TranslateURL: up.server.URL + "/translate",
		},
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var s *ChatSession
	started := make(chan error, 1)
	go func() {
		var startErr error
		s, startErr = Start(t.Context(), config.LocalConfigProvider{Path: path}, output, options)
		started <- startErr
	}()
	var conn *websocket.Conn
	select {
	case conn = <-up.connCh:
	case err := <-started:
		t.Fatalf("Start returned before handshake: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no realtime connection")
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionCreated})
	update := readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	var sc omni.SessionConfig
	if err := json.Unmarshal(update["session"], &sc); err != nil {
		t.Fatal(err)
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	waitOmniState(t, s.omniSession, OmniStateReady)
	return s, up, conn, sc
}

type synthFunc func(context.Context, <-chan string, func([]byte) error) error

func (f synthFunc) Synthesize(ctx context.Context, in <-chan string, emit func([]byte) error) error {
	return f(ctx, in, emit)
}

type translateFunc func(context.Context, string, string) (string, error)

func (f translateFunc) Translate(ctx context.Context, text, target string) (string, error) {
	return f(ctx, text, target)
}

func sendFakeVoiceTurn(t *testing.T, s *ChatSession, up *fakeRealtimeUpstream, conn *websocket.Conn, id string) {
	t.Helper()
	sendFakeVoiceReply(t, s, up, conn, id, "听", "得到。")
}

func sendFakeVoiceReply(t *testing.T, s *ChatSession, up *fakeRealtimeUpstream, conn *websocket.Conn, id string, deltas ...string) {
	t.Helper()
	pcm := bytes.Repeat([]byte{1, 2}, 960)
	if err := s.AppendAudio(pcm); err != nil {
		t.Fatal(err)
	}
	audio := readRealtimeEvent(t, up.events, omni.EventInputAudioBufferAppend)
	var payload string
	if err := json.Unmarshal(audio["audio"], &payload); err != nil || payload != base64.StdEncoding.EncodeToString(pcm) {
		t.Fatalf("incorrect PCM payload: %v", err)
	}
	itemID := "user-" + id
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: itemID})
	waitOmniState(t, s.omniSession, OmniStateUserSpeaking)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped, ItemID: itemID})
	writeRealtimeEvent(t, conn, omni.InputAudioBufferCommittedEvent{Type: omni.EventInputAudioBufferCommitted, ItemID: itemID})
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	// Ignore partial and repeated ASR, and don't speak the text.done echo twice.
	writeRealtimeEvent(t, conn, omni.InputTranscriptEvent{Type: omni.EventInputTranscriptDelta, ItemID: itemID, Transcript: "听"})
	for range 2 {
		writeRealtimeEvent(t, conn, omni.InputTranscriptEvent{Type: omni.EventInputTranscriptCompleted, ItemID: itemID, Transcript: "听得见吗？"})
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: id}})
	for _, delta := range deltas {
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: id, Delta: delta})
	}
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDone, ResponseID: id, Text: strings.Join(deltas, "")})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: id, Status: "completed"}})
}

func TestLocalSessionTwoVoiceTurns(t *testing.T) {
	events := make(chan transport.Event, 64)
	local := transport.LocalTransport{OnEvent: func(e transport.Event) error { events <- e; return nil }}
	options := Options{
		Translator: translateFunc(func(_ context.Context, text, target string) (string, error) {
			if text != "听得到" || target != "ja" {
				t.Errorf("translation request %q -> %s", text, target)
			}
			return "聞こえます。", nil
		}),
		Synthesizer: synthFunc(func(ctx context.Context, text <-chan string, emit func([]byte) error) error {
			for msg := range text {
				if msg != "聞こえます。" {
					return fmt.Errorf("synthesis received %q", msg)
				}
				if err := emit([]byte{0, 1, 2, 3}); err != nil {
					return err
				}
			}
			return ctx.Err()
		}),
	}
	s, up, conn, sc := startLocalTestSession(t, local, options)
	if !slices.Equal(sc.Modalities, []string{"text"}) || sc.TurnDetection == nil || sc.TurnDetection.Type != "server_vad" || sc.TurnDetection.CreateResponse == nil || *sc.TurnDetection.CreateResponse || sc.InputAudioTranscription == nil || len(sc.Tools) != 0 {
		t.Fatalf("bad Qwen session: %+v", sc)
	}
	if !strings.Contains(sc.Instructions, "本地测试角色") || !strings.Contains(sc.Instructions, "小林") {
		t.Fatalf("missing local role: %s", sc.Instructions)
	}
	for _, id := range []string{"one", "two"} {
		sendFakeVoiceTurn(t, s, up, conn, id)
		var order []transport.Kind
		var user, ai, subtitle string
		var pcm []byte
	collect:
		for {
			select {
			case event := <-events:
				order = append(order, event.Kind)
				switch event.Kind {
				case transport.UserTranscript:
					user += event.Text
				case transport.AssistantTranscript:
					ai += event.Text
				case transport.SentenceStart:
					subtitle += event.Text
				case transport.Audio:
					if event.SampleRate != 24000 {
						t.Fatalf("unexpected sample rate: %d", event.SampleRate)
					}
					pcm = append(pcm, event.PCM...)
				case transport.ResponseDone:
					if event.ResponseID != id {
						t.Fatalf("response = %s, want %s", event.ResponseID, id)
					}
					break collect
				}
			case <-s.Done():
				t.Fatal(s.Err())
			case <-time.After(3 * time.Second):
				t.Fatalf("events: %v", order)
			}
		}
		if user != "听得见吗？" || ai != "听得到。" || subtitle != ai || !bytes.Equal(pcm, []byte{0, 1, 2, 3}) {
			t.Fatalf("turn %s: user=%q ai=%q subtitle=%q pcm=%x", id, user, ai, subtitle, pcm)
		}
		last := -1
		for _, kind := range []transport.Kind{transport.SpeechStarted, transport.SpeechStopped, transport.UserTranscript, transport.TTSStart, transport.SentenceStart, transport.Audio, transport.SentenceEnd, transport.TTSStop, transport.ResponseDone} {
			index := slices.Index(order, kind)
			if index <= last {
				t.Fatalf("missing/out of order %s: %v", kind, order)
			}
			last = index
		}
	}
	history := s.History()
	if len(history) != 4 || history[2].Role != "user" || history[3].Role != "assistant" || history[3].Text != "听得到。" {
		t.Fatalf("history = %+v", history)
	}
}

func TestLocalSessionSilentRepliesKeepConnectionUsable(t *testing.T) {
	var translations, tasks, frames atomic.Int32
	done := make(chan string, 1)
	local := transport.LocalTransport{OnEvent: func(e transport.Event) error {
		switch e.Kind {
		case transport.Audio:
			frames.Add(1)
		case transport.ResponseDone:
			done <- e.ResponseID
		}
		return nil
	}}
	options := Options{
		Translator: translateFunc(func(_ context.Context, text, target string) (string, error) {
			translations.Add(1)
			return text, nil
		}),
		Synthesizer: synthFunc(func(ctx context.Context, in <-chan string, emit func([]byte) error) error {
			tasks.Add(1)
			for text := range in {
				if text != "听得到" {
					return fmt.Errorf("unexpected speech: %q", text)
				}
				if err := emit([]byte{1, 2}); err != nil {
					return err
				}
			}
			return ctx.Err()
		}),
	}
	s, up, conn, _ := startLocalTestSession(t, local, options)
	for i, reply := range []string{"...", "-", "  \t\n", "😊😊", "👩🏽‍💻🇯🇵", "？！", "听得到。"} {
		id := fmt.Sprintf("turn-%d", i)
		sendFakeVoiceReply(t, s, up, conn, id, reply)
		select {
		case got := <-done:
			if got != id {
				t.Fatalf("response %q: got %s, want %s", reply, got, id)
			}
		case <-s.Done():
			t.Fatalf("response %q ended the session: %v", reply, s.Err())
		case <-time.After(3 * time.Second):
			t.Fatalf("response %q never completed", reply)
		}
		var want int32
		if reply == "听得到。" {
			want = 1
		}
		if s.Err() != nil || translations.Load() != want || tasks.Load() != want || frames.Load() != want {
			t.Fatalf("reply %q: err=%v translations=%d tasks=%d frames=%d", reply, s.Err(), translations.Load(), tasks.Load(), frames.Load())
		}
	}
}

func TestLocalSessionDirectPlaybackPreventsIdleAndAllowsBargeIn(t *testing.T) {
	started := make(chan struct{})
	interrupted := make(chan struct{}, 1)
	local := transport.LocalTransport{OnEvent: func(e transport.Event) error {
		if e.Kind == transport.Interrupted {
			interrupted <- struct{}{}
		}
		return nil
	}}
	options := Options{
		IdleClose:  250 * time.Millisecond,
		Translator: translateFunc(func(_ context.Context, text, _ string) (string, error) { return text, nil }),
		Synthesizer: synthFunc(func(ctx context.Context, in <-chan string, emit func([]byte) error) error {
			for range in {
			}
			close(started) // all input consumed, audio still draining
			<-ctx.Done()
			return ctx.Err()
		}),
	}
	s, _, conn, _ := startLocalTestSession(t, local, options)
	pending := s.omniSession.callbacks.PlaybackPending
	if pending == nil || pending() {
		t.Fatal("expected idle external playback callback")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- s.SpeakText(ctx, "还没说完") }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !pending() {
		t.Fatal("synthesis not visible to idle or barge-in checks")
	}
	select {
	case <-s.Done():
		t.Fatalf("idle closed during playback: %v", s.Err())
	case <-time.After(2 * options.IdleClose):
	}
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted, ItemID: "barge-in"})
	select {
	case <-interrupted:
	case <-ctx.Done():
		t.Fatal("speech_started did not interrupt direct playback")
	}
	if err := <-finished; !errors.Is(err, context.Canceled) || pending() {
		t.Fatalf("SpeakText = %v, pending = %t", err, pending())
	}
}

func TestLocalSessionReportsFlushFailure(t *testing.T) {
	failure := errors.New("mock CosyVoice failure")
	options := Options{
		Translator: translateFunc(func(_ context.Context, text, target string) (string, error) { return text, nil }),
		Synthesizer: synthFunc(func(ctx context.Context, text <-chan string, emit func([]byte) error) error {
			for range text {
			}
			return failure
		}),
	}
	s, up, conn, _ := startLocalTestSession(t, nil, options)
	sendFakeVoiceTurn(t, s, up, conn, "failed")
	select {
	case <-s.Done():
		if !errors.Is(s.Err(), failure) {
			t.Fatalf("unexpected error: %v", s.Err())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("synthesis error was lost")
	}
}

func TestLocalSessionSurfacesASRFailure(t *testing.T) {
	failed := make(chan error, 1)
	local := transport.LocalTransport{OnEvent: func(e transport.Event) error {
		if e.Kind == transport.ServerError {
			failed <- e.Err
		}
		return nil
	}}
	_, _, conn, _ := startLocalTestSession(t, local, Options{NativeAudio: true})
	writeRealtimeEvent(t, conn, omni.InputTranscriptFailedEvent{
		Type:  omni.EventInputTranscriptFailed,
		Error: omni.ErrorDetail{Code: "asr_failed", Message: "do not expose details"},
	})
	select {
	case err := <-failed:
		if err == nil || !strings.Contains(err.Error(), "asr_failed") || strings.Contains(err.Error(), "details") {
			t.Fatalf("unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing ASR error")
	}
}

func TestDisableHistorySkipsOpeningOrWritingHistoryFile(t *testing.T) {
	histPath := filepath.Join(t.TempDir(), "main-history.json")
	s, _, _, _ := startLocalWithHistory(t, transport.LocalTransport{}, Options{
		NativeAudio:    true,
		DisableHistory: true,
	}, histPath)
	s.saveOmniMessage("user", "【屏幕截图，仅作画面内容...】")
	s.saveOmniMessage("assistant", "哼，这视频有什么好看的。")
	if _, err := os.Stat(histPath); !os.IsNotExist(err) {
		t.Fatalf("DisableHistory=true must never create/write %s (stat err=%v)", histPath, err)
	}
}
