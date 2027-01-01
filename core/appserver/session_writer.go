package appserver

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/gorilla/websocket"
)

// One registry per local server, shared by local sessions and cloud tunnels.
// Only the trusted settings/gesture path can mint a short-lived takeover.
type writerRegistry struct {
	mu       sync.Mutex
	revision int64
	owners   map[string]*writerLease
}

// A confirmed lease transfer must present the same local/cloud credential.
func writerPrincipal(r *http.Request) [32]byte {
	return sha256.Sum256([]byte(r.Header.Get("Authorization") + "\x00" + r.URL.Query().Get("token")))
}

type writerLease struct {
	principal [32]byte
	revision  int64
	conn      *websocket.Conn
	cancel    context.CancelFunc
	ticket    string
	page      context.Context
	until     time.Time
}

func (s *Server) WriterTicket(page context.Context, sid string, revision int64) (string, bool) {
	return s.handler.writers.issue(page, sid, revision)
}
func (r *writerRegistry) issue(page context.Context, sid string, revision int64) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.owners[sid]
	if w == nil || w.revision != revision || page.Err() != nil {
		return "", false
	}
	ticket, err := host.NewToken()
	if err != nil {
		return "", false
	}
	w.ticket = ticket
	w.until = time.Now().Add(5 * time.Second)
	w.page = page
	return ticket, true
}
func closeReadOnly(conn *websocket.Conn, rev int64) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4409, "writer:"+strconv.FormatInt(rev, 10)), time.Now().Add(time.Second))
}
func (r *writerRegistry) claim(sid, ticket string, principal [32]byte, conn *websocket.Conn, cancel context.CancelFunc) (func(), bool) {
	r.mu.Lock()
	if r.owners == nil {
		r.owners = map[string]*writerLease{}
	}
	old := r.owners[sid]
	if old != nil && (ticket == "" || old.ticket != ticket || old.principal != principal || !time.Now().Before(old.until) || old.page.Err() != nil) {
		rev := old.revision
		r.mu.Unlock()
		closeReadOnly(conn, rev)
		return nil, false
	}
	if old == nil && ticket != "" {
		r.mu.Unlock()
		closeReadOnly(conn, 0)
		return nil, false
	}
	r.revision++
	w := &writerLease{principal: principal, revision: r.revision, conn: conn, cancel: cancel}
	r.owners[sid] = w
	r.mu.Unlock()
	if old != nil {
		closeReadOnly(old.conn, w.revision)
		old.cancel()
		_ = old.conn.Close()
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.owners[sid] == w {
			delete(r.owners, sid)
		}
	}, true
}
