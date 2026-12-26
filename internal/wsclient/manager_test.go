package wsclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestManagerHandshakeDoubleHelloMCPAndServerError(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var gotHeaderDevice, gotQueryDevice, gotAuth string
	var gotHello ClientHello
	var gotRegen ClientRegenerate
	var mcpReplyCh = make(chan JSONRPCMessage, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaderDevice = r.Header.Get("Device-Id")
		gotQueryDevice = r.URL.Query().Get("device-id")
		gotAuth = r.Header.Get("Authorization")

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// 1. Read client hello
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = json.Unmarshal(data, &gotHello)

		// 2. Send DOUBLE hello (exact cyber-spirit-server behavior) with 24k/20ms Xiaozhi TTS params
		helloResp := map[string]any{
			"type":       "hello",
			"session_id": "sess-999",
			"agent_id":   "agent-kurisu",
			"version":    1,
			"transport":  "websocket",
			"audio_params": map[string]any{
				"format":         "opus",
				"sample_rate":    24000,
				"channels":       1,
				"frame_duration": 20,
			},
		}
		_ = conn.WriteJSON(helloResp)
		_ = conn.WriteJSON(helloResp)

		// 3. Send MCP initialize with capabilities.vision
		_ = conn.WriteJSON(map[string]any{
			"type": "mcp",
			"payload": map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "initialize",
				"params": map[string]any{
					"protocolVersion": "2025-06-18",
					"capabilities": map[string]any{
						"vision": map[string]any{
							"url":   "http://127.0.0.1:8989/xiaozhi/api/vision",
							"token": "vis-tok",
						},
					},
				},
			},
		})

		// 4. Send explicit type:"server", status:"error" frame (SendServerError)
		_ = conn.WriteJSON(map[string]any{
			"type":    "server",
			"status":  "error",
			"message": "余额不足",
		})

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var probe struct {
				Type    string         `json:"type"`
				Payload JSONRPCMessage `json:"payload"`
			}
			if json.Unmarshal(raw, &probe) == nil {
				switch probe.Type {
				case "mcp":
					mcpReplyCh <- probe.Payload
				case "regenerate":
					_ = json.Unmarshal(raw, &gotRegen)
					return
				}
			}
		}
	}))
	defer srv.Close()

	var readyCount atomic.Int32
	readyCh := make(chan ReadyInfo, 2)
	msgCh := make(chan ServerMessage, 8)
	var mgr *Manager
	mgr = NewManager(Callbacks{
		OnReady: func(info ReadyInfo) {
			readyCount.Add(1)
			readyCh <- info
		},
		OnMessage: func(m ServerMessage) {
			msgCh <- m
		},
		OnMCP: func(rpc JSONRPCMessage) {
			_ = mgr.SendMCP(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result":  map[string]any{"ok": true},
			})
		},
	})
	defer mgr.Disconnect(true)

	emptyPersona := ""
	mgr.Connect(ConnectOptions{
		URL:         strings.Replace(srv.URL, "http://", "ws://", 1),
		DeviceID:    "aa:bb:cc:dd:ee:ff",
		ClientID:    "cli-1",
		AgentID:     "agent-kurisu",
		Token:       "tok-abc",
		ListenMode:  ListenRealtime,
		UserPersona: &emptyPersona,
	})

	select {
	case info := <-readyCh:
		if info.SessionID != "sess-999" || info.AudioParams.SampleRate != 24000 || info.AudioParams.FrameDuration != 20 {
			t.Fatalf("unexpected ready info: %+v", info)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ready")
	}

	// Verify MCP reply round-trip
	select {
	case rep := <-mcpReplyCh:
		if string(rep.ID) != "1" {
			t.Fatalf("unexpected mcp reply id: %s", rep.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for MCP reply")
	}

	// Verify type:"server"/status:"error" delivered
	select {
	case m := <-msgCh:
		if m.Type != "server" || m.Status != "error" || m.Message != "余额不足" {
			t.Fatalf("unexpected server error msg: %+v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server error msg")
	}

	// Verify double hello fired OnReady strictly once
	time.Sleep(80 * time.Millisecond)
	if readyCount.Load() != 1 {
		t.Fatalf("double hello fired OnReady %d times, want 1", readyCount.Load())
	}
	if gotHeaderDevice != "aa:bb:cc:dd:ee:ff" || gotQueryDevice != "aa:bb:cc:dd:ee:ff" || gotAuth != "Bearer tok-abc" {
		t.Fatalf("auth headers/query mismatch: hdr=%q query=%q auth=%q", gotHeaderDevice, gotQueryDevice, gotAuth)
	}
	if gotHello.UserPersona == nil || *gotHello.UserPersona != "" {
		t.Fatalf("expected explicit empty string UserPersona, got %v", gotHello.UserPersona)
	}

	// Send native regenerate frame
	_ = mgr.Send(ClientRegenerate{Type: "regenerate", MessageID: "msg-42", SuppressTTS: true})
	time.Sleep(80 * time.Millisecond)
	if gotRegen.MessageID != "msg-42" || !gotRegen.SuppressTTS {
		t.Fatalf("regenerate frame mismatch: %+v", gotRegen)
	}
}

func TestManager4409FatalFailure(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4409, "replaced"), time.Now().Add(time.Second))
		_ = conn.Close()
	}))
	defer srv.Close()

	var mu sync.Mutex
	var fatalMsg string
	failedCh := make(chan struct{}, 1)

	mgr := NewManager(Callbacks{
		OnState: func(s ConnectionState) {
			if s == StateFailed {
				select {
				case failedCh <- struct{}{}:
				default:
				}
			}
		},
		OnError: func(msg string, fatal bool) {
			if fatal {
				mu.Lock()
				fatalMsg = msg
				mu.Unlock()
			}
		},
	})
	defer mgr.Disconnect(true)

	mgr.Connect(ConnectOptions{
		URL:      strings.Replace(srv.URL, "http://", "ws://", 1),
		DeviceID: "aa:bb:cc:dd:ee:ff",
		ClientID: "cli-1",
	})

	select {
	case <-failedCh:
		mu.Lock()
		msg := fatalMsg
		mu.Unlock()
		if !strings.Contains(msg, "其他页面或设备") {
			t.Fatalf("unexpected 4409 fatal message: %q", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for StateFailed on 4409")
	}
}
