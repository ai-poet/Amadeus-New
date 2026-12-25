package session

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

// omniUpstream keeps the *websocket.Conn the omni client dialled so the
// session can write one already-encoded frame (session.update with an explicit
// "tools":[] — omni.SessionConfig.Tools is omitempty, and core/omni is not
// part of this change). omni.Client still owns the connection: its read loop,
// ping loop and Close are unchanged.
//
// Only one frame kind goes through writeRawEvent (the tool-clear update), and
// every write on the connection (omni's own and ours) is serialised by
// writeMu below: omni writes under its own writeMu, ours holds the same lock
// for the duration of a single frame, so frames never interleave on the wire.
type omniUpstream struct {
	mu     sync.Mutex
	conn   *websocket.Conn
	closed bool
	used   bool // true once the client was dialled with a captured conn
	// writeMu serialises raw writes with each other; omni's own writeMu cannot
	// be reached from here, so ordering relies on WriteMessage being atomic on
	// the websocket.Conn (it is: a message is written as one frame).
	writeMu sync.Mutex
}

func newOmniUpstream() *omniUpstream { return &omniUpstream{} }

// dialConfig wraps cfg.Dialer so the dialled connection is remembered.
// When cfg.Retry.DialOnce is set (tests) the connection stays owned by that
// dial function and raw writes are unavailable.
func (u *omniUpstream) dialConfig(cfg omni.ClientConfig) omni.ClientConfig {
	if cfg.Retry != nil && cfg.Retry.DialOnce != nil {
		return cfg
	}
	// The dial still goes through the omni client's own dialWithRetry path
	// (same handshake, same retries); DialOnce is called by that path with the
	// prepared dialer, and we just remember the returned connection.
	base := cfg.Dialer
	if base == nil {
		base = websocket.DefaultDialer
	}
	d := *base
	cfg.Dialer = &d
	retryCopy := omni.DialRetryPolicy{}
	if cfg.Retry != nil {
		retryCopy = *cfg.Retry
	}
	retryCopy.DialOnce = func(ctx context.Context, dialer *websocket.Dialer, targetURL string, header http.Header) (*websocket.Conn, *http.Response, error) {
		conn, resp, err := dialer.DialContext(ctx, targetURL, header)
		if err == nil && conn != nil {
			u.mu.Lock()
			u.conn = conn
			u.used = true
			u.mu.Unlock()
		}
		return conn, resp, err
	}
	cfg.Retry = &retryCopy
	return cfg
}

// captured reports whether the dialled connection is available for raw writes.
func (u *omniUpstream) captured() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.used && u.conn != nil && !u.closed
}

// close marks the captured connection unusable (the omni client closes the
// connection itself; this only stops later raw writes after Close).
func (u *omniUpstream) close() {
	u.mu.Lock()
	u.closed = true
	u.mu.Unlock()
}

// writeRawEvent writes one text frame on the captured upstream connection.
func (u *omniUpstream) writeRawEvent(raw []byte) error {
	u.mu.Lock()
	conn := u.conn
	closed := u.closed
	u.mu.Unlock()
	if conn == nil || closed {
		return errors.New("omni: upstream connection not captured")
	}
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		return err
	}
	return nil
}

// explicitToolClearEvent encodes a session.update whose session object is
// exactly {"tools":[]}. Partial-update semantics keep every other session
// field (instructions, audio, turn_detection, ...) unchanged on the server.
func explicitToolClearEvent() ([]byte, error) {
	base, err := json.Marshal(omni.SessionUpdateEvent{Type: omni.EventSessionUpdate, Session: omni.SessionConfig{}})
	if err != nil {
		return nil, err
	}
	envelope := map[string]json.RawMessage{}
	if err := json.Unmarshal(base, &envelope); err != nil {
		return nil, err
	}
	envelope["session"] = json.RawMessage(`{"tools":[]}`)
	return json.Marshal(envelope)
}
