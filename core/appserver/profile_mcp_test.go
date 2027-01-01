package appserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/memory"
	"github.com/ai-poet/amadeus-system-new/core/session"
	"github.com/ai-poet/amadeus-system-new/core/transport"
	"github.com/gorilla/websocket"
)

type principalEcho struct{}

func (principalEcho) Run(_ context.Context, p memory.Principal, _ string, _ json.RawMessage) (json.RawMessage, error) {
	return json.Marshal(memory.Object{"ok": true, "revision": 1, "path": "memories/notes.md", "content": p.SessionID, "bytes": len(p.SessionID), "modifiedAtMs": 1, "fileRevision": 1})
}
func TestProfileConnectionBinding(t *testing.T) {
	reg := mcp.NewRegistry()
	mcp.RegisterMemoryTools(reg, principalEcho{}, nil)
	builtin := mcp.NewClient(mcp.NewServer(mcp.ServerOptions{Registry: reg}))
	defer builtin.Close()
	ready := make(chan *mcp.Client, 2)
	h, err := NewHandler(Options{
		BindMemory: func(id string) func(context.Context) context.Context {
			return func(ctx context.Context) context.Context {
				return mcp.WithMemoryPrincipal(ctx, memory.Principal{ProfileID: "profile_0123456789", Actor: "model", SessionID: id})
			}
		},
		SessionOptions: session.Options{MCP: builtin},
		SessionStarter: func(_ context.Context, req SessionRequest, out transport.ServerTransport) (Session, error) {
			ready <- req.MCP
			return newFakeSession(out), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	seen := map[string]bool{}
	for range 2 {
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/xiaozhi/v1", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err = conn.WriteJSON(map[string]any{"type": "hello", "memoryConnection": "spoof"}); err != nil {
			t.Fatal(err)
		}
		var hello struct {
			MemoryConnection string `json:"memoryConnection"`
		}
		conn.SetReadDeadline(time.Now().Add(4 * time.Second))
		if err = conn.ReadJSON(&hello); err != nil || hello.MemoryConnection == "" || hello.MemoryConnection == "spoof" || seen[hello.MemoryConnection] {
			t.Fatal(hello, err)
		}
		seen[hello.MemoryConnection] = true
		select {
		case client := <-ready:
			if err = client.Initialize(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err = client.ListTools(ctx); err != nil {
				t.Fatal(err)
			}
			result, err := client.CallTool(ctx, "memory_read", []byte(`{"path":"memories/notes.md"}`))
			if err != nil || !strings.Contains(mcp.ResultText(result), hello.MemoryConnection) {
				t.Fatal(err, result)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
