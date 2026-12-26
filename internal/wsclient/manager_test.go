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

	var stateMu sync.Mutex
	var gotHeaderDevice, gotQueryDevice, gotAuth string
	var gotHello ClientHello
	var gotRegen ClientRegenerate
	regenCh := make(chan struct{}, 1)
	var mcpReplyCh = make(chan JSONRPCMessage, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stateMu.Lock()
		gotHeaderDevice = r.Header.Get("Device-Id")
		gotQueryDevice = r.URL.Query().Get("device-id")
		gotAuth = r.Header.Get("Authorization")
		stateMu.Unlock()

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
		var hello ClientHello
		_ = json.Unmarshal(data, &hello)
		stateMu.Lock()
		gotHello = hello
		stateMu.Unlock()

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
					var regen ClientRegenerate
					_ = json.Unmarshal(raw, &regen)
					stateMu.Lock()
					gotRegen = regen
					stateMu.Unlock()
					select {
					case regenCh <- struct{}{}:
					default:
					}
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
	stateMu.Lock()
	hdrDev, qryDev, authHdr, helloSnap := gotHeaderDevice, gotQueryDevice, gotAuth, gotHello
	stateMu.Unlock()
	if hdrDev != "aa:bb:cc:dd:ee:ff" || qryDev != "aa:bb:cc:dd:ee:ff" || authHdr != "Bearer tok-abc" {
		t.Fatalf("auth headers/query mismatch: hdr=%q query=%q auth=%q", hdrDev, qryDev, authHdr)
	}
	if helloSnap.UserPersona == nil || *helloSnap.UserPersona != "" {
		t.Fatalf("expected explicit empty string UserPersona, got %v", helloSnap.UserPersona)
	}

	// Send native regenerate frame
	_ = mgr.Send(ClientRegenerate{Type: "regenerate", MessageID: "msg-42", SuppressTTS: true})
	select {
	case <-regenCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for regenerate frame")
	}
	stateMu.Lock()
	regenSnap := gotRegen
	stateMu.Unlock()
	if regenSnap.MessageID != "msg-42" || !regenSnap.SuppressTTS {
		t.Fatalf("regenerate frame mismatch: %+v", regenSnap)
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

func TestSendExpiringDropsStaleQueuedMessage(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	handshakingCh := make(chan struct{}, 1)
	allowHello := make(chan struct{})
	var mu sync.Mutex
	var gotTexts []string
	var gotVideoControls []string
	gotFreshCh := make(chan struct{}, 2)
	gotLiveVideoCh := make(chan struct{}, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// Read client hello, then pause before sending server hello so the manager
		// stays in StateHandshaking while messages are queued.
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		select {
		case handshakingCh <- struct{}{}:
		default:
		}
		<-allowHello
		_ = conn.WriteJSON(map[string]any{
			"type":       "hello",
			"session_id": "sess-exp",
			"agent_id":   "agent-1",
			"version":    1,
			"transport":  "websocket",
		})

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var probe struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Action string `json:"action"`
			}
			if json.Unmarshal(raw, &probe) != nil {
				continue
			}
			mu.Lock()
			switch probe.Type {
			case "text":
				gotTexts = append(gotTexts, probe.Text)
				if probe.Text == "fresh-msg" {
					select {
					case gotFreshCh <- struct{}{}:
					default:
					}
				}
			case "video_control":
				gotVideoControls = append(gotVideoControls, probe.Action)
				if probe.Action == "live-start" {
					select {
					case gotLiveVideoCh <- struct{}{}:
					default:
					}
				}
			}
			mu.Unlock()
		}
	}))
	defer srv.Close()

	readyCh := make(chan struct{}, 2)
	mgr := NewManager(Callbacks{
		OnReady: func(ReadyInfo) {
			select {
			case readyCh <- struct{}{}:
			default:
			}
		},
	})
	defer mgr.Disconnect(true)

	mgr.Connect(ConnectOptions{
		URL:      strings.Replace(srv.URL, "http://", "ws://", 1),
		DeviceID: "aa:bb:cc:dd:ee:ff",
		ClientID: "cli-exp",
	})

	select {
	case <-handshakingCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for client hello")
	}

	// Queue messages while handshaking (not yet StateConnected):
	// 1. Short-TTL expiring message (50ms) -> must expire and NOT replay.
	// 2. Normal Send (default 60s TTL) -> must replay upon hello completion.
	// 3. SendImmediate -> must NOT be queued or replayed.
	if err := mgr.SendExpiring(ClientText{Type: "text", Text: "stale-msg"}, 50*time.Millisecond); err != nil {
		t.Fatalf("SendExpiring: %v", err)
	}
	if err := mgr.Send(ClientText{Type: "text", Text: "fresh-msg"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := mgr.SendImmediate(ClientVideoControl{Type: "video_control", Action: "stale-start"}); err != nil {
		t.Fatalf("SendImmediate while handshaking: %v", err)
	}

	// Wait past the 50ms TTL, then let the handshake complete.
	time.Sleep(90 * time.Millisecond)
	close(allowHello)

	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ready")
	}
	select {
	case <-gotFreshCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for replayed fresh-msg")
	}

	// Verify SendImmediate works once connected.
	if err := mgr.SendImmediate(ClientVideoControl{Type: "video_control", Action: "live-start"}); err != nil {
		t.Fatalf("SendImmediate while connected: %v", err)
	}
	select {
	case <-gotLiveVideoCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for live-start video_control")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotTexts) != 1 || gotTexts[0] != "fresh-msg" {
		t.Fatalf("expected only [fresh-msg] replayed, got %v", gotTexts)
	}
	if len(gotVideoControls) != 1 || gotVideoControls[0] != "live-start" {
		t.Fatalf("expected only [live-start] video_control (no queued stale-start), got %v", gotVideoControls)
	}
}
