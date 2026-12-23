package session

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniBoundedCompletedResponses(t *testing.T) {
	s, err := NewOmniSession(OmniSessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s.responseLifecycles["waiting"] = &omniResponseLifecycle{cancelled: true}
	heap := func() uint64 {
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before := heap()
	const turns = 8192
	for i := range turns {
		// Non-interned IDs make retained heap growth measurable.
		s.markResponseCompleted(fmt.Sprintf("%s-%d", strings.Repeat("x", 2048), i))
	}
	after := heap()
	t.Logf("%d turns: live heap before=%d after=%d retained IDs=%d", turns, before, after, len(s.completedResponses))
	if after > before+4<<20 || len(s.completedResponses) != maxCompletedResponses {
		t.Fatal("completed ID cache grew with turn count")
	}
	s.responseInProgress = true // A subsequent create has not received its ID.
	expired := strings.Repeat("x", 2048) + "-0"
	s.handleResponseDone(&omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: expired}})
	if !s.responseInProgress || s.acceptsActiveResponse(expired) {
		t.Fatal("expired ID claimed pending turn")
	}
	done := &omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "waiting", Usage: &omni.ResponseUsage{TotalTokens: 3}}}
	s.handleResponseDone(done)
	s.handleResponseDone(done)

	if len(s.responseLifecycles) != 0 || !s.responseInProgress {
		t.Fatal("late response applied to pending turn")
	}
}
