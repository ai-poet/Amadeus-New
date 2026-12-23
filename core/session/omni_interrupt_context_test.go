package session

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func waitAssistantTranscripts(t *testing.T, mu *sync.Mutex, transcripts *[]string, want ...string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		got := append([]string(nil), (*transcripts)...)
		mu.Unlock()
		if len(got) == len(want) {
			ok := true
			for i := range want {
				if got[i] != want[i] {
					ok = false
					break
				}
			}
			if ok {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("assistant transcripts = %#v, want %#v", got, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func readAssistantItem(t *testing.T, events <-chan map[string]json.RawMessage, wantText string) {
	t.Helper()
	event := readRealtimeEvent(t, events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(event["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Type != "message" || item.Role != "assistant" || len(item.Content) != 1 ||
		item.Content[0].Type != "output_text" || item.Content[0].Text != wantText {
		t.Fatalf("assistant item = %+v, want text %q", item, wantText)
	}
}

func TestOmniInterruptedResponsePreservesAssistantContext(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var mu sync.Mutex
	var transcripts []string
	mu2 := &mu
	autoCreate := false
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu2.Lock()
			transcripts = append(transcripts, text)
			mu2.Unlock()
		},
	}, func(config *OmniSessionConfig) {
		config.Session.TurnDetection.CreateResponse = &autoCreate
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_1"}})
	// 使用 OpenAI GA 别名验证 response.output_text.delta 也能累积。
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseOutputTextDelta, ResponseID: "resp_1", ItemID: "item_1", Delta: "你现在"})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "resp_1", ItemID: "item_1", Delta: "看到一只猫"})
	// 打断：没有 response.done。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
	waitAssistantTranscripts(t, mu2, &transcripts, "你现在看到一只猫")

	// 下一轮：先补为被打断轮次的 assistant item，再发起新的 response.create。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	readAssistantItem(t, upstream.events, "你现在看到一只猫")
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_2"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "resp_2", ItemID: "item_2", Delta: "好的。"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_2", Status: "completed"}})
	waitOmniState(t, session, OmniStateReady)
	waitAssistantTranscripts(t, mu2, &transcripts, "你现在看到一只猫", "好的。")

	// 正常完成的一轮不再补 assistant item，避免重复写上下文。
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func TestOmniEmptyInterruptedResponseDoesNotInject(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var mu struct {
		sync.Mutex
	}
	mu2 := &mu.Mutex
	var transcripts []string
	autoCreate := false
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu2.Lock()
			transcripts = append(transcripts, text)
			mu2.Unlock()
		},
	}, func(config *OmniSessionConfig) {
		config.Session.TurnDetection.CreateResponse = &autoCreate
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "empty"}})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	mu2.Lock()
	defer mu2.Unlock()
	if len(transcripts) != 0 {
		t.Fatalf("empty interrupted response persisted: %#v", transcripts)
	}
}

func TestOmniInterruptedResponseContextOrderAndIdempotency(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var mu struct {
		sync.Mutex
	}
	mu2 := &mu.Mutex
	var transcripts []string
	autoCreate := false
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu2.Lock()
			transcripts = append(transcripts, text)
			mu2.Unlock()
		},
	}, func(config *OmniSessionConfig) {
		config.Session.TurnDetection.CreateResponse = &autoCreate
	})
	// 第一轮：输出部分文本后被 speech_started 打断。
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "第一段。"})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
	waitAssistantTranscripts(t, mu2, &transcripts, "第一段。")

	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	readAssistantItem(t, upstream.events, "第一段。")
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)

	// 第二轮：再次被打断，随后 r1 的迟到 response.done 不得重复记录。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r2"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r2", ItemID: "a2", Delta: "第二段。"})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r1", Status: "cancelled"}})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	readAssistantItem(t, upstream.events, "第二段。")
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	waitAssistantTranscripts(t, mu2, &transcripts, "第一段。", "第二段。")

	// r2 的迟到 done 也不得再次补发 item。
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r2", Status: "cancelled"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r3"}})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r3", Status: "completed"}})
	waitOmniState(t, session, OmniStateReady)
	waitAssistantTranscripts(t, mu2, &transcripts, "第一段。", "第二段。")
}

func TestOmniFailedResponsePreservesPartialAssistantContext(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var mu struct {
		sync.Mutex
	}
	mu2 := &mu.Mutex
	var transcripts []string
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu2.Lock()
			transcripts = append(transcripts, text)
			mu2.Unlock()
		},
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "failed"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseAudioTranscriptDelta, ResponseID: "failed", ItemID: "a1", Delta: "失败前"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "failed", Status: "failed"}})
	waitOmniState(t, session, OmniStateReady)
	waitAssistantTranscripts(t, mu2, &transcripts, "失败前")

	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readAssistantItem(t, upstream.events, "失败前")
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func TestOmniInterruptedContextFlushedBeforeManualCommit(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var transcripts []string
	var mu sync.Mutex
	autoCreate := false
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu.Lock()
			transcripts = append(transcripts, text)
			mu.Unlock()
		},
	}, func(config *OmniSessionConfig) {
		config.Session.TurnDetection.CreateResponse = &autoCreate
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "部分回复"})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
	waitAssistantTranscripts(t, &mu, &transcripts, "部分回复")

	if err := session.Commit(); err != nil {
		t.Fatal(err)
	}
	// manual 模式必须先补 assistant item，再提交新一轮用户音频。
	readAssistantItem(t, upstream.events, "部分回复")
	readRealtimeEvent(t, upstream.events, omni.EventInputAudioBufferCommit)
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func TestOmniSpeechStartedFlushesPendingFromCancelledResponse(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var transcripts []string
	var mu sync.Mutex
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu.Lock()
			transcripts = append(transcripts, text)
			mu.Unlock()
		},
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "已说内容"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r1", Status: "cancelled"}})
	waitAssistantTranscripts(t, &mu, &transcripts, "已说内容")
	waitOmniState(t, session, OmniStateReady)

	// 上游先 cancelled，随后 speech_started；即使期间没有新音频帧也必须在新一轮前补 assistant item。
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readAssistantItem(t, upstream.events, "已说内容")
}

func TestOmniLateCompletedResponseDropsPendingAssistantItem(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var transcripts []string
	var mu sync.Mutex
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu.Lock()
			transcripts = append(transcripts, text)
			mu.Unlock()
		},
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "局部"})
	deadline := time.Now().Add(time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == "局部" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transcript delta was not processed")
		}
		time.Sleep(time.Millisecond)
	}
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
	waitAssistantTranscripts(t, &mu, &transcripts, "局部")

	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r1", Status: "completed"}})
	deadline = time.Now().Add(time.Second)
	for {
		session.mu.RLock()
		pending := len(session.pendingAssistant)
		session.mu.RUnlock()
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("late completed response did not drop pending assistant item")
		}
		time.Sleep(time.Millisecond)
	}
	if err := session.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "下一句"}}); err != nil {
		t.Fatal(err)
	}
	userItem := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(userItem["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Role != "user" || len(item.Content) != 1 || item.Content[0].Text != "下一句" {
		t.Fatalf("expected only user item, got %+v", item)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	waitAssistantTranscripts(t, &mu, &transcripts, "局部")
}

func TestOmniFailedResponseCallbackDoesNotCancelNextResponse(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(string) {
			once.Do(func() { close(entered) })
			<-release
		},
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "失败内容"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r1", Status: "failed"}})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("AssistantTranscript callback did not run")
	}
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readAssistantItem(t, upstream.events, "失败内容")
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r2"}})
	close(release)
	deadline := time.Now().Add(time.Second)
	for !session.acceptsActiveResponse("r2") {
		if time.Now().After(deadline) {
			t.Fatal("r2 was not activated")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case event := <-upstream.events:
		var eventType string
		_ = json.Unmarshal(event["type"], &eventType)
		if eventType == omni.EventResponseCancel {
			t.Fatalf("late r1 failure cancelled r2: %v", event)
		}
		t.Fatalf("unexpected event after r2 activation: %s", eventType)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestOmniUpstreamClosePreservesPartialTranscript(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	transcripts := make(chan string, 1)
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) { transcripts <- text },
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseOutputAudioTranscriptDelta, ResponseID: "r1", ItemID: "a1", Delta: "异常断流前"})
	deadline := time.Now().Add(time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == "异常断流前" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transcript delta was not processed")
		}
		time.Sleep(time.Millisecond)
	}
	session.endUpstreamRead(omni.ErrClientClosed)
	select {
	case text := <-transcripts:
		if text != "异常断流前" {
			t.Fatalf("saved=%q", text)
		}
	case <-time.After(time.Second):
		t.Fatal("upstream failure did not save partial transcript")
	}
}

func TestOmniInterruptedTranscriptKeepsMultipleContentParts(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	transcripts := make(chan string, 1)
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) { transcripts <- text },
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseOutputAudioTranscriptDelta, ResponseID: "r1", ItemID: "a1", ContentIndex: 0, Delta: "第一段"})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseOutputAudioTranscriptDone, ResponseID: "r1", ItemID: "a1", ContentIndex: 0, Transcript: "第一段"})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseOutputAudioTranscriptDelta, ResponseID: "r1", ItemID: "a1", ContentIndex: 1, Delta: " 第二段"})
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	waitOmniState(t, session, OmniStateInterrupted)
	select {
	case text := <-transcripts:
		if text != "第一段 第二段" {
			t.Fatalf("saved=%q", text)
		}
	case <-time.After(time.Second):
		t.Fatal("multiple content parts not preserved")
	}
}

func TestOmniSpeechStartedFlushesAssistantBeforeSpeechStopped(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var transcripts []string
	var mu sync.Mutex
	autoCreate := false
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			mu.Lock()
			transcripts = append(transcripts, text)
			mu.Unlock()
		},
	}, func(config *OmniSessionConfig) {
		config.Session.TurnDetection.CreateResponse = &autoCreate
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "上一句"})
	deadline := time.Now().Add(time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == "上一句" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transcript delta was not processed")
		}
		time.Sleep(time.Millisecond)
	}
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	// speech_started 与 speech_stopped 之间没有新的 AppendAudio，也必须已补发 assistant item。
	readAssistantItem(t, upstream.events, "上一句")
	waitAssistantTranscripts(t, &mu, &transcripts, "上一句")
	writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped})
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func TestOmniInterruptCancelBarrierPrecedesNextResponse(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		Interrupted: func() {
			close(entered)
			<-release
		},
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "正在播放"})
	deadline := time.Now().Add(time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == "正在播放" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transcript delta was not processed")
		}
		time.Sleep(time.Millisecond)
	}
	interruptDone := make(chan error, 1)
	go func() { interruptDone <- session.Interrupt() }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("Interrupted callback did not run")
	}
	createDone := make(chan error, 1)
	go func() { createDone <- session.CreateResponse() }()
	select {
	case err := <-createDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("next response blocked on cancel barrier")
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	readAssistantItem(t, upstream.events, "正在播放")
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	close(release)
	if err := <-interruptDone; err != nil {
		t.Fatal(err)
	}
}

func TestOmniCloseReentrantHistoryCallbackDoesNotDeadlock(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var self *OmniSession
	var once sync.Once
	saved := make(chan string, 1)
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) {
			once.Do(func() {
				if self != nil {
					_ = self.Close()
				}
				saved <- text
			})
		},
	})
	self = session
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "收尾"})
	deadline := time.Now().Add(time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == "收尾" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transcript delta was not processed")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { _ = session.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close deadlocked in reentrant AssistantTranscript callback")
	}
	select {
	case text := <-saved:
		if text != "收尾" {
			t.Fatalf("saved=%q", text)
		}
	case <-time.After(time.Second):
		t.Fatal("partial transcript was not saved before close")
	}
}

func TestOmniRealUpstreamCloseDrainsBufferedTranscript(t *testing.T) {
	for i := 0; i < 10; i++ {
		upstream := newFakeRealtimeUpstream(t)
		saved := make(chan string, 1)
		session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
			AssistantTranscript: func(text string) { saved <- text },
		})
		if err := session.CreateResponse(); err != nil {
			t.Fatal(err)
		}
		readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
		writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
		writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "断流尾部"})
		_ = conn.Close()
		select {
		case text := <-saved:
			if text != "断流尾部" {
				t.Fatalf("run %d saved=%q", i, text)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("run %d buffered transcript lost on websocket close", i)
		}
	}
}

func TestOmniInterruptDiscardDoesNotQueueAssistantContext(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	saved := make(chan string, 1)
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		AssistantTranscript: func(text string) { saved <- text },
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "废弃内容"})
	deadline := time.Now().Add(time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == "废弃内容" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transcript delta was not processed")
		}
		time.Sleep(time.Millisecond)
	}
	if err := session.InterruptDiscard(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	select {
	case text := <-saved:
		t.Fatalf("discarded transcript was saved: %q", text)
	case <-time.After(50 * time.Millisecond):
	}
	if err := session.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "重来"}}); err != nil {
		t.Fatal(err)
	}
	userItem := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(userItem["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Role != "user" || item.Content[0].Text != "重来" {
		t.Fatalf("expected only user item, got %+v", item)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func TestOmniInterruptDiscardClearsPreviouslyQueuedPending(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "discard me"})
	deadline := time.Now().Add(time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == "discard me" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("transcript delta was not processed")
		}
		time.Sleep(time.Millisecond)
	}
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r1", Status: "cancelled"}})
	deadline = time.Now().Add(time.Second)
	for {
		session.mu.RLock()
		pending := len(session.pendingAssistant)
		session.mu.RUnlock()
		if pending == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected queued pending assistant context")
		}
		time.Sleep(time.Millisecond)
	}
	if err := session.InterruptDiscard(); err != nil {
		t.Fatal(err)
	}
	if err := session.CreateUserMessage([]omni.ConversationContent{{Type: "input_text", Text: "regenerate"}}); err != nil {
		t.Fatal(err)
	}
	itemEv := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(itemEv["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Role != "user" || item.Content[0].Text != "regenerate" {
		t.Fatalf("expected queued partial discarded, got %+v", item)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}

func waitOmniTranscript(t *testing.T, session *OmniSession, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		session.transcriptMu.Lock()
		got := session.transcript.text.String()
		session.transcriptMu.Unlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("transcript = %q, want %q", got, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestOmniConcurrentCloseWaitsForHistoryPersist(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	persistEntered := make(chan struct{})
	releasePersist := make(chan struct{})
	var persistOnce sync.Once
	var mu sync.Mutex
	var persisted []string
	var turnEndedAt time.Time
	turnEndedCh := make(chan struct{}, 1)
	notified := make(chan string, 2)
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		PersistAssistantTranscript: func(text string) {
			persistOnce.Do(func() { close(persistEntered) })
			<-releasePersist
			mu.Lock()
			persisted = append(persisted, text)
			mu.Unlock()
		},
		AssistantTranscript: func(text string) { notified <- text },
		TurnEnded: func(TurnEnded) {
			mu.Lock()
			turnEndedAt = time.Now()
			mu.Unlock()
			select {
			case turnEndedCh <- struct{}{}:
			default:
			}
		},
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "收尾"})
	waitOmniTranscript(t, session, "收尾")

	firstDone := make(chan struct{})
	go func() {
		session.endTurn(TurnEndedUpstreamError, omni.ErrClientClosed)
		close(firstDone)
	}()
	select {
	case <-persistEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("persist callback did not run")
	}
	// 第二个并发 Close 必须等待历史持久化完成，且 TurnEnded 也必须晚于持久化。
	secondDone := make(chan struct{})
	go func() {
		_ = session.Close()
		close(secondDone)
	}()
	select {
	case <-secondDone:
		t.Fatal("concurrent Close returned before history persisted")
	case <-time.After(50 * time.Millisecond):
	}
	select {
	case <-turnEndedCh:
		t.Fatal("TurnEnded fired before history persisted")
	default:
	}
	close(releasePersist)
	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent Close did not finish after persist")
	}
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("first Close did not finish after persist")
	}
	select {
	case <-turnEndedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("TurnEnded did not fire")
	}
	mu.Lock()
	if len(persisted) != 1 || persisted[0] != "收尾" {
		t.Fatalf("persisted = %#v", persisted)
	}
	if turnEndedAt.IsZero() {
		t.Fatal("TurnEnded timestamp missing")
	}
	mu.Unlock()
	select {
	case text := <-notified:
		if text != "收尾" {
			t.Fatalf("notified = %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("assistant notification missing")
	}
}

func TestOmniInterruptCloseWaitsForHistoryPersist(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	persistEntered := make(chan struct{})
	releasePersist := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	var persisted []string
	session, conn := startFakeOmniSession(t, upstream, OmniCallbacks{
		PersistAssistantTranscript: func(text string) {
			once.Do(func() { close(persistEntered) })
			<-releasePersist
			mu.Lock()
			persisted = append(persisted, text)
			mu.Unlock()
		},
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "打断落库"})
	waitOmniTranscript(t, session, "打断落库")

	interruptDone := make(chan error, 1)
	go func() { interruptDone <- session.Interrupt() }()
	select {
	case <-persistEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("interrupt persist did not run")
	}
	closeDone := make(chan struct{})
	go func() {
		_ = session.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
		t.Fatal("Close returned before in-flight interrupt history persisted")
	case <-time.After(50 * time.Millisecond):
	}
	close(releasePersist)
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not finish after persist")
	}
	select {
	case <-interruptDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Interrupt did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(persisted) != 1 || persisted[0] != "打断落库" {
		t.Fatalf("persisted = %#v", persisted)
	}
}

func TestOmniLateInterruptCleanupDoesNotClearNextTurnExternalTTS(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	external := newFakeOmniExternalTTS()
	blocked := make(chan struct{})
	release := make(chan struct{})
	var interruptedOnce sync.Once
	var interrupted atomic.Int32
	var assistantOnce sync.Once
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
		AssistantTranscript: func(string) {
			first := false
			assistantOnce.Do(func() { first = true })
			if first {
				close(blocked)
				<-release
			}
		},
		Interrupted: func() {
			interruptedOnce.Do(func() { interrupted.Add(1) })
		},
	}, func(config *OmniSessionConfig) {
		config.TTSMode = OmniTTSModeExternalTTS
		config.ExternalTTS = external
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "旧轮"})
	waitOmniTranscript(t, session, "旧轮")

	interruptDone := make(chan error, 1)
	go func() { interruptDone <- session.Interrupt() }()
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("assistant history notification did not run")
	}

	// 新轮在旧轮打断收尾阻塞期间启动并完成模型回复，播放仍属于新轮。
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readAssistantItem(t, upstream.events, "旧轮")
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r2"}})
	writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r2", ItemID: "a2", Delta: "新轮"})
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r2", Status: "completed"}})
	select {
	case id := <-external.flushCh:
		if id != "r2" {
			t.Fatalf("flush id = %q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("new turn external TTS was not flushed")
	}
	close(release)
	select {
	case err := <-interruptDone:
		if err != nil {
			t.Fatalf("Interrupt failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Interrupt did not finish")
	}
	time.Sleep(20 * time.Millisecond)
	external.mu.Lock()
	defer external.mu.Unlock()
	if external.interrupts != 0 {
		t.Fatalf("late old-turn cleanup interrupted new turn external TTS %d times", external.interrupts)
	}
	if got := interrupted.Load(); got != 0 {
		t.Fatalf("late old-turn cleanup fired Interrupted callback %d times", got)
	}
}

func TestOmniDrainOnlyKeepsHistoryAndTerminalEvents(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	_, _ = startFakeOmniSession(t, upstream, OmniCallbacks{})
	if shouldDrainOmniEvent(&omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStopped}) {
		t.Fatal("speech_stopped must not start a new request while draining")
	}
	if shouldDrainOmniEvent(&omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted}) {
		t.Fatal("speech_started must not trigger barge-in while draining")
	}
	if shouldDrainOmniEvent(&omni.FunctionCallArgumentsDoneEvent{ResponseID: "r"}) {
		t.Fatal("tool call must not start while draining")
	}
	if !shouldDrainOmniEvent(&omni.ErrorEvent{Type: omni.EventError}) {
		t.Fatal("pending request rejection must be drained without business callbacks")
	}
	if !shouldDrainOmniEvent(&omni.ResponseEvent{Type: omni.EventResponseCreated}) {
		t.Fatal("buffered response.created must bind trailing transcript during drain")
	}
	if !shouldDrainOmniEvent(&omni.AudioTranscriptDeltaEvent{ResponseID: "r", Delta: "x"}) {
		t.Fatal("tail transcript must be drained")
	}
	if !shouldDrainOmniEvent(&omni.ResponseEvent{Type: omni.EventResponseDone}) {
		t.Fatal("response.done/usage must be drained")
	}
}

func TestOmniSpeechStartedFlushWaitsForExistingCancelBarrier(t *testing.T) {
	for _, speaking := range []bool{false, true} {
		name := "no-playback"
		if speaking {
			name = "playback-pending"
		}
		t.Run(name, func(t *testing.T) {
			upstream := newFakeRealtimeUpstream(t)
			session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{
				PlaybackPending: func() bool { return speaking },
			}, nil)
			if err := session.CreateResponse(); err != nil {
				t.Fatal(err)
			}
			readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
			writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
			writeRealtimeEvent(t, conn, omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseTextDelta, ResponseID: "r1", ItemID: "a1", Delta: "待补发"})
			writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r1", Status: "cancelled"}})
			deadline := time.Now().Add(2 * time.Second)
			for {
				session.mu.RLock()
				pending := len(session.pendingAssistant)
				session.mu.RUnlock()
				if pending == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("pending assistant context did not appear")
				}
				time.Sleep(time.Millisecond)
			}
			barrier := make(chan struct{})
			session.mu.Lock()
			session.cancelBarrier = barrier
			session.mu.Unlock()
			writeRealtimeEvent(t, conn, omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
			select {
			case event := <-upstream.events:
				var eventType string
				_ = json.Unmarshal(event["type"], &eventType)
				t.Fatalf("flush bypassed cancel barrier: %s", eventType)
			case <-time.After(30 * time.Millisecond):
			}
			session.mu.Lock()
			session.cancelBarrier = nil
			session.mu.Unlock()
			close(barrier)
			readAssistantItem(t, upstream.events, "待补发")
		})
	}
}

func TestOmniDrainCancelledResponseCreatedDoesNotCancelUpstream(t *testing.T) {
	session, err := NewOmniSession(OmniSessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	session.mu.Lock()
	session.state = OmniStateReady
	session.pendingResponses = []*omniResponseLifecycle{{cancelled: true}}
	session.mu.Unlock()
	session.handleDrainEvent(&omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "late"}})
	session.mu.RLock()
	_, remembered := session.cancelledResponses["late"]
	_, hasLifecycle := session.responseLifecycles["late"]
	state := session.state
	session.mu.RUnlock()
	if !remembered || !hasLifecycle {
		t.Fatalf("drain created did not bind cancelled lifecycle: remembered=%v hasLifecycle=%v", remembered, hasLifecycle)
	}
	if state != OmniStateReady {
		t.Fatalf("drain created changed state to %s", state)
	}
}

func TestOmniNewResponseAdvancesPlaybackGeneration(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var advanced atomic.Int32
	session, conn := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{}, func(config *OmniSessionConfig) {
		config.AdvancePlaybackGeneration = func() { advanced.Add(1) }
	})
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	if advanced.Load() != 0 {
		t.Fatalf("normal response advance playback called %d times, want 0", advanced.Load())
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCancel)
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	if advanced.Load() != 1 {
		t.Fatalf("post-interrupt response advance playback called %d times, want 1", advanced.Load())
	}
}

func TestOmniInterruptWithoutActiveOutputStillAdvancesNextPlayback(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	var advanced atomic.Int32
	session, _ := startFakeOmniSessionWithConfig(t, upstream, OmniCallbacks{}, func(config *OmniSessionConfig) {
		config.AdvancePlaybackGeneration = func() { advanced.Add(1) }
	})
	if err := session.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if err := session.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
	if advanced.Load() != 1 {
		t.Fatalf("advance playback after interrupt with no active output = %d, want 1", advanced.Load())
	}
}
