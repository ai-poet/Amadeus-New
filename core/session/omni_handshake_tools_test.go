package session

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/omni"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

func registerHandshakeTestTool(reg *mcp.Registry, gate *atomic.Bool) {
	reg.Register(mcp.Tool{
		Name:        "self.reminder.create",
		Description: "create reminder",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"body":{"type":"string"}},"required":["body"]}`),
	}, mcp.GateFunc(gate.Load), func(context.Context, json.RawMessage) (mcp.CallToolResult, error) {
		return mcp.NewTextResult(`{"ok":true}`, false), nil
	})
}

// startSessionWithDialHook starts a ChatSession against a fake Qwen upstream,
// calling onDial right before the realtime dial is performed (i.e. after
// loadOmniTools/subscription and before the handshake). It returns the started
// session and the raw upstream event channel (only frames after the handshake
// session.update are left on it).
func startSessionWithDialHook(t *testing.T, client *mcp.Client, onDial func()) (*ChatSession, chan map[string]json.RawMessage) {
	t.Helper()
	up := newFakeRealtimeUpstream(t)
	profile := config.File{
		APIKey: "fake",
		Role:   config.Role{SystemPrompt: "本地测试角色", UserName: "小林"},
		Qwen: config.Qwen{
			RealtimeURL:     up.url() + "/api-ws/v1/realtime",
			TTSInferenceURL: up.url() + "/inference",
			TranslateURL:    up.server.URL + "/translate",
		},
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	dialer := &websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			once.Do(func() {
				if onDial != nil {
					onDial()
				}
			})
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, addr)
		},
	}
	sessionCh := make(chan *ChatSession, 1)
	started := make(chan error, 1)
	go func() {
		s, startErr := Start(t.Context(), config.LocalConfigProvider{Path: path}, transport.LocalTransport{}, Options{
			MCP:              client,
			Dialer:           dialer,
			HandshakeTimeout: 3 * time.Second,
			IdleClose:        -1,
			NativeAudio:      true,
		})
		sessionCh <- s
		started <- startErr
	}()
	var conn *websocket.Conn
	select {
	case conn = <-up.connCh:
	case err := <-started:
		t.Fatalf("Start returned before handshake: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no realtime connection")
	}
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionCreated})
	readRealtimeEvent(t, up.events, omni.EventSessionUpdate)
	writeRealtimeEvent(t, conn, omni.SessionEvent{Type: omni.EventSessionUpdated})
	if err := <-started; err != nil {
		t.Fatalf("Start: %v", err)
	}
	s := <-sessionCh
	t.Cleanup(func() { _ = s.Close() })
	return s, up.events
}

// waitForClearingUpdate waits for a session.update carrying "tools":[] on the
// upstream event channel.
func waitForClearingUpdate(t *testing.T, events <-chan map[string]json.RawMessage) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-events:
			if string(ev["type"]) != `"`+omni.EventSessionUpdate+`"` {
				continue
			}
			var sess map[string]json.RawMessage
			if err := json.Unmarshal(ev["session"], &sess); err != nil {
				continue
			}
			if raw, ok := sess["tools"]; ok && strings.TrimSpace(string(raw)) == "[]" {
				return
			}
			t.Fatalf("unexpected session.update while waiting for the clear: %s", ev["session"])
		case <-deadline:
			t.Fatal("missing clearing session.update (tools:[])")
		}
	}
}

// TestStartOmniSessionClearsToolsDisabledDuringHandshake covers R-B3: a tool
// gate change that lands while the realtime handshake is dialling. The
// subscription-triggered refresh waits on refreshMu (held by startOmniSession
// until the final alignment) and the OmniSession is not published yet, so the
// change cannot be pushed during Start. The handshake must not mark the newer
// desired snapshot applied; the final alignment (after Start) re-lists and
// must send an explicit tools:[] clear so the model-side tool list is revoked.
func TestStartOmniSessionClearsToolsDisabledDuringHandshake(t *testing.T) {
	var gate atomic.Bool
	gate.Store(true)
	reg := mcp.NewRegistry()
	registerHandshakeTestTool(reg, &gate)
	srv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	client := mcp.NewClient(srv)
	defer client.Close()

	s, events := startSessionWithDialHook(t, client, func() {
		// Before the dial: the handshake session.update will carry the tool
		// (sc.Tools was built by loadOmniTools while the gate was on).
		// Change the visible tools now: the debounced subscription refresh
		// fires during the dial but blocks on refreshMu (held by
		// startOmniSession), so the change is only picked up by the final
		// alignment after Start.
		gate.Store(false)
		reg.Refresh()
		time.Sleep(250 * time.Millisecond) // debounce fires during the dial
	})

	waitForClearingUpdate(t, events)
	if need, hash := s.toolsNeedPush(); need {
		t.Fatalf("tools still need a push after the clear was sent (hash=%s)", hash)
	}
}

// TestStartOmniSessionCompensatesGateChangeRightBeforeDial covers a gate
// change landing between the first ListTools and the dial: the final
// alignment after Start re-lists and must still push the clear.
func TestStartOmniSessionCompensatesGateChangeRightBeforeDial(t *testing.T) {
	var gate atomic.Bool
	gate.Store(true)
	reg := mcp.NewRegistry()
	registerHandshakeTestTool(reg, &gate)
	srv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	client := mcp.NewClient(srv)
	defer client.Close()

	_, events := startSessionWithDialHook(t, client, func() {
		gate.Store(false)
		reg.Refresh()
	})
	waitForClearingUpdate(t, events)
}

// TestLoadOmniToolsDegradesWhenInitialListFails covers R-S5: an initial
// tools/list failure degrades to an empty tool set and does not fail startup.
func TestLoadOmniToolsDegradesWhenInitialListFails(t *testing.T) {
	tr := &listFailingTransport{recv: make(chan []byte, 4)}
	client := mcp.NewClientWithOptions(mcp.ClientOptions{Transport: tr})
	defer client.Close()
	s := &ChatSession{ctx: t.Context(), mcpClient: client}
	tools, defs, err := s.loadOmniTools(t.Context())
	if err != nil {
		t.Fatalf("initial tools/list failure must degrade, got error: %v", err)
	}
	if len(tools) != 0 || len(defs) != 0 {
		t.Fatalf("expected empty tools on tools/list failure, got %d/%d", len(tools), len(defs))
	}
	// Runtime refresh keeps returning the error (refreshOmniTools logs it and
	// keeps the previous snapshot).
	if _, _, err := s.fetchMCPTools(t.Context()); err == nil {
		t.Fatal("fetchMCPTools must still report the list error to refreshOmniTools")
	}
}

// listFailingTransport answers initialize successfully but tools/list with an
// error result.
type listFailingTransport struct {
	recv chan []byte
}

func (f *listFailingTransport) Send(_ context.Context, msg []byte) error {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.Unmarshal(msg, &req); err != nil {
		return err
	}
	switch req.Method {
	case mcp.MethodInitialize:
		reply := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"x","version":"1"},"capabilities":{}}}`
		go func() { f.recv <- []byte(reply) }()
	case mcp.MethodToolsList:
		reply := `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":-32603,"message":"list failed"}}`
		go func() { f.recv <- []byte(reply) }()
	}
	return nil
}
func (f *listFailingTransport) Recv() <-chan []byte { return f.recv }
func (f *listFailingTransport) Close() error        { return nil }

// testInProcTransport is a minimal JSON-RPC transport over mcp.Server.HandleJSONRPC
// (same shape as mcp's in-process transport), so the test can interpose on
// Send.
type testInProcTransport struct {
	srv  *mcp.Server
	recv chan []byte
	done chan struct{}
	once sync.Once
}

func newTestInProcTransport(srv *mcp.Server) *testInProcTransport {
	tr := &testInProcTransport{srv: srv, recv: make(chan []byte, 64), done: make(chan struct{})}
	srv.OnToolsUpdated(func(msg []byte) {
		cp := append([]byte(nil), msg...)
		select {
		case <-tr.done:
		case tr.recv <- cp:
		default:
		}
	})
	return tr
}

func (tr *testInProcTransport) Send(ctx context.Context, msg []byte) error {
	payload := append([]byte(nil), msg...)
	go func() {
		reply, ok := tr.srv.HandleJSONRPC(ctx, payload)
		if !ok {
			return
		}
		select {
		case <-tr.done:
		case <-ctx.Done():
		case tr.recv <- reply:
		}
	}()
	return nil
}
func (tr *testInProcTransport) Recv() <-chan []byte { return tr.recv }
func (tr *testInProcTransport) Close() error        { tr.once.Do(func() { close(tr.done) }); return nil }

// delayedListTransport interposes on Send: the FIRST tools/list reply is held
// until release is closed (later ones answer immediately). A
// subscription-driven refresh goroutine can start meanwhile but blocks on
// refreshMu until the handshake path releases it; the final alignment then
// re-lists and pushes the current state.
type delayedListTransport struct {
	inner     *testInProcTransport
	firstList chan struct{}
	release   chan struct{}
	listed    atomic.Int32
}

func (d *delayedListTransport) Send(ctx context.Context, msg []byte) error {
	var req struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(msg, &req)
	if req.Method == mcp.MethodToolsList && d.listed.Add(1) == 1 {
		// Answer the first list NOW (capturing the stale snapshot = the tool is
		// visible) but hold the reply until release.
		reply, ok := d.inner.srv.HandleJSONRPC(ctx, msg)
		close(d.firstList)
		if ok {
			go func() {
				<-d.release
				select {
				case <-d.inner.done:
				case d.inner.recv <- reply:
				}
			}()
		}
		return nil
	}
	return d.inner.Send(ctx, msg)
}
func (d *delayedListTransport) Recv() <-chan []byte { return d.inner.Recv() }
func (d *delayedListTransport) Close() error        { return d.inner.Close() }

// TestHandshakeFinalAlignmentOvertakesStaleFirstList covers a stale first
// tools/list reply: the reply is delayed and captured while the tool was still
// visible; the gate is flipped off meanwhile; when the stale reply arrives the
// handshake snapshot is stale and the final re-list must push the clear so the
// model side matches the server.
func TestHandshakeFinalAlignmentOvertakesStaleFirstList(t *testing.T) {
	var gate atomic.Bool
	gate.Store(true)
	reg := mcp.NewRegistry()
	registerHandshakeTestTool(reg, &gate)
	srv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	tr := &delayedListTransport{inner: newTestInProcTransport(srv), firstList: make(chan struct{}), release: make(chan struct{})}
	client := mcp.NewClientWithOptions(mcp.ClientOptions{Transport: tr, Debounce: 20 * time.Millisecond})
	defer client.Close()

	go func() {
		<-tr.firstList
		// The first list is held; flip the gate off and notify. The
		// subscription-driven refresh goroutine starts but waits on refreshMu;
		// the handshake's own final re-list delivers the clear once the stale
		// reply has been overtaken.
		gate.Store(false)
		reg.Refresh()
		time.Sleep(150 * time.Millisecond)
		close(tr.release)
	}()

	_, events := startSessionWithDialHook(t, client, func() {
		time.Sleep(250 * time.Millisecond) // let the interleaving happen before the dial
	})
	waitForClearingUpdate(t, events)
}
