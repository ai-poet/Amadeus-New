package store

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestHistoryBoundedAndIsolated(t *testing.T) {
	m := &Memory{}
	for i := 0; i <= maxMessages; i++ {
		if err := m.Append(Message{Role: "user", Text: strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	got := m.Messages()
	if len(got) != maxMessages || got[0].Text != "1" {
		t.Fatal("history is not a sliding window")
	}
	got[0].Text = "changed"
	if m.Messages()[0].Text != "1" {
		t.Fatal("caller mutated history")
	}
}

func TestJSONHistoryReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	h, err := OpenJSON(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file created before first message")
	}
	msg := Message{Role: "assistant", Text: "你好"}
	if err := h.Append(msg); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenJSON(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Messages(); len(got) != 1 || got[0] != msg {
		t.Fatalf("reopened history: %v", got)
	}
	if err := os.WriteFile(path, []byte("[] invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJSON(path); err == nil {
		t.Fatal("accepted malformed history")
	}
}
