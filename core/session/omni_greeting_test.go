package session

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

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func readRealtimeSessionInstructions(t *testing.T, event map[string]json.RawMessage) string {
	t.Helper()
	var session struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(event["session"], &session); err != nil {
		t.Fatal(err)
	}
	return session.Instructions
}

type qwenGreetingTestUpstream struct {
	server   *httptest.Server
	events   chan map[string]json.RawMessage
	conn     *websocket.Conn
	writeMu  sync.Mutex
	acked    bool
	closedCh chan struct{}
}

func (u *qwenGreetingTestUpstream) writeEvent(t *testing.T, event any) {
	t.Helper()
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	writeRealtimeEvent(t, u.conn, event)
}

func newQwenGreetingTestUpstream(t *testing.T) *qwenGreetingTestUpstream {
	t.Helper()
	upstream := &qwenGreetingTestUpstream{
		events:   make(chan map[string]json.RawMessage, 64),
		closedCh: make(chan struct{}),
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		upstream.writeMu.Lock()
		upstream.conn = conn
		// 千问方言建连后服务端先下发 session.created，客户端再发初始 session.update。
		_ = conn.WriteJSON(omni.SessionEvent{Type: omni.EventSessionCreated, Session: omni.DefaultSessionConfig()})
		upstream.writeMu.Unlock()
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				close(upstream.closedCh)
				return
			}
			var event map[string]json.RawMessage
			if err := json.Unmarshal(payload, &event); err != nil {
				continue
			}
			var eventType string
			_ = json.Unmarshal(event["type"], &eventType)
			if eventType == omni.EventSessionUpdate {
				if !upstream.acked {
					upstream.acked = true
				} else {
					upstream.events <- event
				}
				upstream.writeMu.Lock()
				_ = conn.WriteJSON(omni.SessionEvent{Type: omni.EventSessionUpdated, Session: omni.DefaultSessionConfig()})
				upstream.writeMu.Unlock()
				continue
			}
			upstream.events <- event
		}
	}))
	t.Cleanup(func() {
		if upstream.conn != nil {
			_ = upstream.conn.Close()
		}
		upstream.server.Close()
	})
	return upstream
}

func (u *qwenGreetingTestUpstream) url() string {
	return "ws" + strings.TrimPrefix(u.server.URL, "http")
}

func startQwenGreetingTestSession(t *testing.T, baseInstructions string) (*qwenGreetingTestUpstream, *OmniSession) {
	t.Helper()
	upstream := newQwenGreetingTestUpstream(t)
	sessionConfig := omni.DefaultQwenSessionConfig(true, "", "")
	sessionConfig.Instructions = baseInstructions
	session, err := NewOmniSession(OmniSessionConfig{
		Upstream: omni.ClientConfig{
			URL:     upstream.url(),
			Model:   "qwen3.8-omni-flash-realtime",
			Dialect: omni.DialectQwen,
		},
		Session:     sessionConfig,
		TurnTimeout: 2 * time.Second,
		Callbacks:   OmniCallbacks{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	started := make(chan error, 1)
	go func() { started <- session.Start(context.Background()) }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待千问假上游握手超时")
	}
	waitOmniState(t, session, OmniStateReady)
	return upstream, session
}

func TestOmniSessionProactiveGreetingUsesTemporaryInstructionsWithoutUserItem(t *testing.T) {
	const base = "你是原角色设定"
	upstream, session := startQwenGreetingTestSession(t, base)

	if err := session.CreateProactiveGreetingResponse("临时问候指令"); err != nil {
		t.Fatal(err)
	}
	// 千问方言下 session.update 的动态 instructions 不生效（2026-12-18 生产故障）：
	// 问候指令直接放进 response.create.instructions，不再先发 session.update，
	// 会话级 instructions 从来没被改过，也就不需要恢复。
	requireVoiceResponse(t, upstream.events, base+"\n\n临时问候指令")

	upstream.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_greet"}})
	upstream.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_greet", Status: "completed"}})
	waitOmniState(t, session, OmniStateReady)
	assertNoQwenEvent(t, upstream.events)
}

func TestOmniSessionProactiveGreetingRestoresInstructionsWhenCancelled(t *testing.T) {
	const base = "你是原角色设定"
	upstream, session := startQwenGreetingTestSession(t, base)

	if err := session.CreateProactiveGreetingResponse("临时问候指令"); err != nil {
		t.Fatal(err)
	}
	requireVoiceResponse(t, upstream.events, base+"\n\n临时问候指令")

	upstream.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseCreated, Response: omni.Response{ID: "resp_greet_cancel"}})
	upstream.writeEvent(t, omni.ResponseEvent{Type: omni.EventResponseDone, Response: omni.Response{ID: "resp_greet_cancel", Status: "cancelled"}})
	waitOmniState(t, session, OmniStateReady)
	// 问候指令只挂在 response.create 上，会话级 instructions 没被改：取消后无需任何 restore。
	assertNoQwenEvent(t, upstream.events)
}

func TestOmniSessionProactiveGreetingRejectsWhenResponseInProgress(t *testing.T) {
	const base = "你是原角色设定"
	upstream, session := startQwenGreetingTestSession(t, base)

	if err := session.CreateProactiveGreetingResponse("临时问候指令"); err != nil {
		t.Fatal(err)
	}
	requireVoiceResponse(t, upstream.events, base+"\n\n临时问候指令")
	if err := session.CreateProactiveGreetingResponse("第二次问候指令"); err == nil {
		t.Fatal("expected second greeting while response active to be rejected")
	}
}

func TestOmniSessionProactiveGreetingFallsBackToUserMessageForOpenAIDialect(t *testing.T) {
	upstream := newFakeRealtimeUpstream(t)
	session, _ := startFakeOmniSession(t, upstream, OmniCallbacks{})

	if err := session.CreateProactiveGreetingResponse("临时问候指令"); err != nil {
		t.Fatal(err)
	}
	itemEvent := readRealtimeEvent(t, upstream.events, omni.EventConversationItemCreate)
	var item omni.ConversationItem
	if err := json.Unmarshal(itemEvent["item"], &item); err != nil {
		t.Fatal(err)
	}
	if item.Type != "message" || item.Role != "user" || len(item.Content) != 1 || !strings.Contains(item.Content[0].Text, "临时问候指令") {
		t.Fatalf("fallback greeting item = %+v", item)
	}
	readRealtimeEvent(t, upstream.events, omni.EventResponseCreate)
}
