package session

import (
	"context"
	"encoding/base64"
	"sync"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

type fakeOmniExternalTTS struct {
	mu         sync.Mutex
	texts      []string
	flushes    []string
	interrupts int
	flushCh    chan string
}

func newFakeOmniExternalTTS() *fakeOmniExternalTTS {
	return &fakeOmniExternalTTS{flushCh: make(chan string, 4)}
}

func (f *fakeOmniExternalTTS) AppendText(_ context.Context, _ string, delta string) error {
	f.mu.Lock()
	f.texts = append(f.texts, delta)
	f.mu.Unlock()
	return nil
}

func (f *fakeOmniExternalTTS) Flush(_ context.Context, responseID string) error {
	f.mu.Lock()
	f.flushes = append(f.flushes, responseID)
	f.mu.Unlock()
	f.flushCh <- responseID
	return nil
}

func (f *fakeOmniExternalTTS) Interrupt() {
	f.mu.Lock()
	f.interrupts++
	f.mu.Unlock()
}

func TestOmniSessionOmniAudioModeDoesNotFeedExternalTTS(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	external := newFakeOmniExternalTTS()
	recording := newOmniRecording()
	doneCh := make(chan string, 1)
	callbacks := recording.callbacks()
	callbacks.ResponseDone = func(responseID string) { doneCh <- responseID }
	session, conn := startFakeOmniSessionWithConfig(t, upstream, callbacks, func(config *OmniSessionConfig) {
		config.TTSMode = OmniTTSModeAudio
		config.ExternalTTS = external
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_audio"}})
	writeRealtimeEvent(t, conn, omni.AudioDeltaEvent{
		Type: omni.EventResponseAudioDelta, ResponseID: "resp_audio",
		Delta: base64.StdEncoding.EncodeToString(testPCMBytes(make([]int16, 480))),
	})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseAudioTranscriptDelta, ResponseID: "resp_audio", Delta: "直出"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_audio", Status: "completed"}})
	select {
	case <-recording.audioCh:
	case <-time.After(2 * time.Second):
		t.Fatal("omni_audio 未下发上游音频")
	}
	select {
	case responseID := <-doneCh:
		if responseID != "resp_audio" {
			t.Fatalf("response.done ID = %q", responseID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("omni_audio 未完成有序收尾")
	}
	external.mu.Lock()
	defer external.mu.Unlock()
	if len(external.texts) != 0 || len(external.flushes) != 0 {
		t.Fatalf("omni_audio 不应喂 external TTS：texts=%v flushes=%v", external.texts, external.flushes)
	}
}

func TestOmniSessionExternalTTSModeIgnoresOmniAudioAndFeedsTextInOrder(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	external := newFakeOmniExternalTTS()
	var mu sync.Mutex
	audioCount := 0
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		Audio: func([]byte) {
			mu.Lock()
			audioCount++
			mu.Unlock()
		},
	}, func(config *OmniSessionConfig) {
		config.TTSMode = OmniTTSModeExternalTTS
		config.ExternalTTS = external
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_external"}})
	writeRealtimeEvent(t, conn, omni.AudioDeltaEvent{
		Type: omni.EventResponseAudioDelta, ResponseID: "resp_external",
		Delta: base64.StdEncoding.EncodeToString(testPCMBytes(make([]int16, 480))),
	})
	for _, delta := range []string{"第一句", "第二句", "第三句"} {
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{
			Type: omni.EventResponseAudioTranscriptDelta, ResponseID: "resp_external", Delta: delta,
		})
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_external", Status: "completed"}})
	select {
	case responseID := <-external.flushCh:
		if responseID != "resp_external" {
			t.Fatalf("flush response ID = %q", responseID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("external_tts 未在 response.done 冲刷")
	}
	external.mu.Lock()
	defer external.mu.Unlock()
	if len(external.texts) != 3 || external.texts[0] != "第一句" || external.texts[1] != "第二句" || external.texts[2] != "第三句" {
		t.Fatalf("external_tts 文本顺序 = %v", external.texts)
	}
	mu.Lock()
	defer mu.Unlock()
	if audioCount != 0 {
		t.Fatalf("external_tts 下发了 %d 个 omni 音频帧", audioCount)
	}
}

func TestOmniSessionExternalTTSInterruptClearsManagerBridge(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	external := newFakeOmniExternalTTS()
	session, _ := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{}, func(config *OmniSessionConfig) {
		config.TTSMode = OmniTTSModeExternalTTS
		config.ExternalTTS = external
	})
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	external.mu.Lock()
	defer external.mu.Unlock()
	if external.interrupts != 1 {
		t.Fatalf("external_tts 打断次数 = %d", external.interrupts)
	}
}

func TestOmniSessionCloseDrainsQueuedAudioBeforeClosing(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	audioCh := make(chan []byte, 4)
	var firstOnce sync.Once
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		Audio: func(frame []byte) {
			audioCh <- frame
			firstOnce.Do(func() {
				close(firstStarted)
				<-releaseFirst
			})
		},
	}, nil)
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_close"}})
	for range 2 {
		writeRealtimeEvent(t, conn, omni.AudioDeltaEvent{
			Type: omni.EventResponseAudioDelta, ResponseID: "resp_close",
			Delta: base64.StdEncoding.EncodeToString(testPCMBytes(make([]int16, 1440))),
		})
	}
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("首帧未进入下行回调")
	}
	<-audioCh
	deadline := time.Now().Add(time.Second)
	for session.queue.Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if session.queue.Len() == 0 {
		t.Fatal("第二帧未进入队列")
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- session.Close() }()
	deadline = time.Now().Add(time.Second)
	for session.State() != OmniStateClosing && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if session.State() != OmniStateClosing {
		t.Fatal("Close 未进入 closing 状态")
	}
	// closing 在 queue.Close 前设置；给关闭协程一个明确窗口完成队列关闭。
	time.Sleep(20 * time.Millisecond)
	close(releaseFirst)
	select {
	case <-audioCh:
	case <-time.After(2 * time.Second):
		t.Fatal("关闭时丢弃了已排队尾帧")
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("排空后 Close 未返回")
	}
	if session.State() != OmniStateClosed {
		t.Fatalf("Close 后状态 = %s", session.State())
	}
}
