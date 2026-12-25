package omni

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestClearToolsSendsExplicitEmptyToolsField verifies that ClearTools puts an
// explicit "tools":[] on the wire (UpdateSession would omit the field because
// SessionConfig.Tools is omitempty) and nothing else in the session object.
func TestClearToolsSendsExplicitEmptyToolsField(t *testing.T) {
	received := make(chan []byte, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			received <- append([]byte(nil), payload...)
		}
	}))
	defer srv.Close()

	client, err := Dial(context.Background(), ClientConfig{URL: "ws" + strings.TrimPrefix(srv.URL, "http")})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()

	// A typed UpdateSession with empty Tools omits the field (the reason ClearTools exists).
	if err := client.UpdateSession(SessionConfig{}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	select {
	case raw := <-received:
		if strings.Contains(string(raw), `"tools"`) {
			t.Fatalf("typed empty update must not carry tools: %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for typed session.update")
	}

	if err := client.ClearTools(); err != nil {
		t.Fatalf("ClearTools: %v", err)
	}
	select {
	case raw := <-received:
		var wire struct {
			Type    string                     `json:"type"`
			Session map[string]json.RawMessage `json:"session"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Fatalf("unmarshal: %v (%s)", err, raw)
		}
		if wire.Type != EventSessionUpdate {
			t.Fatalf("type = %q, want %q", wire.Type, EventSessionUpdate)
		}
		rawTools, ok := wire.Session["tools"]
		if !ok {
			t.Fatalf("ClearTools frame has no tools field: %s", raw)
		}
		if strings.TrimSpace(string(rawTools)) != "[]" {
			t.Fatalf("tools = %s, want []", rawTools)
		}
		if len(wire.Session) != 1 {
			t.Fatalf("clear frame should only carry tools, got %s", raw)
		}
		if _, hasEventID := wire.Session["event_id"]; hasEventID {
			t.Fatalf("unexpected event_id: %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for ClearTools frame")
	}
}

// TestClearToolsSharesWriterWithOtherFrames is a -race regression guard for
// the single-writer contract: an in-flight CancelResponse (whose write is held
// open by a slow server read) must not race with ClearTools on the same
// websocket connection.
func TestClearToolsSharesWriterWithOtherFrames(t *testing.T) {
	release := make(chan struct{})
	var closeRelease sync.Once
	closeGate := func() { closeRelease.Do(func() { close(release) }) }
	received := make(chan string, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, WriteBufferSize: 4096}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// Block the first read so the client's first write sits in progress.
		<-release
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var ev struct {
				Type    string `json:"type"`
				Session struct {
					Tools *[]json.RawMessage `json:"tools"`
				} `json:"session"`
			}
			_ = json.Unmarshal(payload, &ev)
			if ev.Session.Tools != nil && len(*ev.Session.Tools) == 0 {
				received <- "clear"
			} else {
				received <- ev.Type
			}
		}
	}))
	defer srv.Close()
	defer closeGate()

	client, err := Dial(context.Background(), ClientConfig{URL: "ws" + strings.TrimPrefix(srv.URL, "http")})
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()

	// Fill the socket buffers so the first write blocks until the server reads.
	big := strings.Repeat("x", 1<<20)
	writesDone := make(chan error, 1)
	go func() {
		err := client.CreateUserMessage([]ConversationContent{{Type: "input_text", Text: big}})
		writesDone <- err
	}()
	time.Sleep(50 * time.Millisecond)

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if err := client.CancelResponse("resp_1"); err != nil {
				errs <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if err := client.ClearTools(); err != nil {
				errs <- err
				return
			}
		}
	}()
	time.Sleep(30 * time.Millisecond)
	closeGate()
	wg.Wait()
	if err := <-writesDone; err != nil {
		t.Fatalf("big write: %v", err)
	}
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent write error: %v", err)
	}
	// Every frame must arrive as a whole, well-formed message.
	seen := 0
	deadline := time.After(5 * time.Second)
	for seen < 41 {
		select {
		case kind := <-received:
			if kind != "clear" && kind != EventResponseCancel && kind != EventConversationItemCreate {
				t.Fatalf("unexpected frame kind %q", kind)
			}
			seen++
		case <-deadline:
			t.Fatalf("only received %d/41 frames", seen)
		}
	}
}
