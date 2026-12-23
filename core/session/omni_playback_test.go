package session

import (
	"context"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniDiscardQueuedOutputAcrossDoneAndInterrupt(t *testing.T) {
	for _, doneFirst := range []bool{true, false} {
		called := false
		s, err := NewOmniSession(OmniSessionConfig{Callbacks: OmniCallbacks{Text: func(string) { called = true }, ResponseDone: func(string) { called = true }}})
		if err != nil {
			t.Fatal(err)
		}
		s.ctx = context.Background()
		id := "response"
		s.handleResponseCreated(&omni.ResponseEvent{Response: omni.Response{ID: id}})
		s.translateAndQueue(&omni.AudioTranscriptDeltaEvent{Type: omni.EventResponseAudioTranscriptDelta, ResponseID: id, Delta: "stale"})
		done := &omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: id}}
		if doneFirst {
			s.handleResponseDone(done)
		}
		s.handleEvent(&omni.SpeechEvent{Type: omni.EventInputAudioBufferSpeechStarted})
		if s.State() != OmniStateInterrupted {
			t.Fatalf("doneFirst=%v state=%v", doneFirst, s.State())
		}
		if !doneFirst {
			s.handleResponseDone(done)
		}
		for s.queue.Len() > 0 {
			item, _ := s.queue.Pop()
			s.emitOutput(item)
		}
		if called {
			t.Fatalf("stale output; doneFirst=%v", doneFirst)
		}
	}
}
