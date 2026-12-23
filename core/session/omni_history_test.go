package session

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniVoiceHistoryAndReplay(t *testing.T) {
	historyPath := filepath.Join(t.TempDir(), "history.json")
	options := Options{NativeAudio: true}
	first, up, conn, _ := startLocalWithHistory(t, nil, options, historyPath)
	for range 2 {
		writeRealtimeEvent(t, conn, omni.InputTranscriptEvent{Type: omni.EventInputTranscriptCompleted, ItemID: "u1", Transcript: "几点？"})
	}
	if err := first.omniSession.CreateResponse(); err != nil {
		t.Fatal(err)
	}
	readRealtimeEvent(t, up.events, omni.EventResponseCreate)
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "r1"}})
	for _, event := range []omni.AudioTranscriptDeltaEvent{
		{Type: omni.EventResponseTextDelta, Delta: "三"},
		{Type: omni.EventResponseTextDelta, Delta: "点。"},
		{Type: omni.EventResponseTextDone, Text: "三点。整"},
		{Type: omni.EventResponseAudioTranscriptDone, Transcript: "三点。整"},
	} {
		event.ResponseID, event.ItemID = "r1", "a1"
		writeRealtimeEvent(t, conn, event)
	}
	writeRealtimeEvent(t, conn, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "r1", Status: "completed"}})
	waitOmniState(t, first.omniSession, OmniStateReady)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	messages := first.History()
	if len(messages) != 2 || messages[0].Role != "user" || messages[0].Text != "几点？" ||
		messages[1].Role != "assistant" || messages[1].Text != "三点。整" {
		t.Fatalf("history=%v", messages)
	}

	_, next, _, _ := startLocalWithHistory(t, nil, options, historyPath)
	for _, message := range messages {
		event := readRealtimeEvent(t, next.events, omni.EventConversationItemCreate)
		var item omni.ConversationItem
		if err := json.Unmarshal(event["item"], &item); err != nil {
			t.Fatal(err)
		}
		if item.Role != message.Role || len(item.Content) != 1 || item.Content[0].Text != message.Text {
			t.Fatalf("replay = %+v", item)
		}
	}
}
