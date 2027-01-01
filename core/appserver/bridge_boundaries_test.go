package appserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/transport"
	"github.com/gorilla/websocket"
)

func TestBridgeWriterTakeover(t *testing.T) {
	h, err := NewHandler(Options{SessionStarter: func(_ context.Context, _ SessionRequest, out transport.ServerTransport) (Session, error) {
		return newFakeSession(out), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	srv := httptest.NewServer(h)
	defer srv.Close()
	dial := func(ticket string) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/xiaozhi/v1?writer_ticket="+ticket, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		if ws.WriteJSON(map[string]string{"type": "hello", "session_id": "same"}) != nil {
			t.Fatal("hello")
		}
		return ws
	}
	readOnly := func(ws *websocket.Conn) int64 {
		t.Helper()
		_, _, err := ws.ReadMessage()
		var closed *websocket.CloseError
		if !errors.As(err, &closed) || closed.Code != 4409 {
			t.Fatalf("expected 4409: %v", err)
		}
		rev, e := strconv.ParseInt(strings.TrimPrefix(closed.Text, "writer:"), 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		return rev
	}
	a := dial("")
	if _, _, err = a.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	rev := readOnly(dial(""))
	if _, ok := h.writers.issue(t.Context(), "same", rev+1); ok {
		t.Fatal("stale revision")
	}
	page, cancel := context.WithCancel(t.Context())
	ticket, ok := h.writers.issue(page, "same", rev)
	if !ok {
		t.Fatal("ticket")
	}
	cancel()
	readOnly(dial(ticket))
	ticket, ok = h.writers.issue(t.Context(), "same", rev)
	if !ok {
		t.Fatal("ticket")
	}
	b := dial(ticket)
	if _, _, err = b.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if readOnly(a) <= rev {
		t.Fatal("writer revision")
	}
	readOnly(dial(ticket))
}

func TestCloudProxyWriteAndBudget(t *testing.T) {
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		for _, size := range []int{0, 2, cloudProxyMaxReplayBody, cloudProxyMaxReplayBody + 1} {
			req, _ := http.NewRequest(method, "https://example.test", strings.NewReader(strings.Repeat("x", size)))
			req.Header.Set("Idempotency-Key", "untrusted")
			calls := 0
			rt := newCloudProxyRetryTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.GetBody != nil || r.Header.Get("Idempotency-Key") != "" {
					t.Fatal("unsafe replay")
				}
				n, _ := io.Copy(io.Discard, r.Body)
				if n != int64(size) {
					t.Fatal("lost upload")
				}
				return nil, io.EOF
			}))
			_, _ = rt.RoundTrip(req)
			if calls != 1 {
				t.Fatal(method, size, calls)
			}
		}
	}
	for _, method := range []string{"GET", "HEAD"} {
		req, _ := http.NewRequest(method, "https://example.test", nil)
		calls := 0
		var end time.Time
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			d, ok := r.Context().Deadline()
			if !ok || calls > 1 && !d.Equal(end) {
				t.Fatal("retry reset budget")
			}
			end = d
			return nil, io.EOF
		})
		_, _ = newCloudProxyRetryTransport(newCloudProxyRetryTransport(base)).RoundTrip(req)
		if calls != 2 {
			t.Fatal(method, calls)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", "https://example.test", nil)
	calls := 0
	rt := newCloudProxyRetryTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		<-r.Context().Done()
		return nil, io.EOF
	}))
	_, _ = rt.RoundTrip(r)
	_, _ = rt.RoundTrip(r)
	if calls != 1 {
		t.Fatal("retried after deadline", calls)
	}
}

func TestCloudProxyStripsLocalTicket(t *testing.T) {
	attempts := 0
	h, err := NewHandler(Options{BackendMode: BackendModeCloud, CloudManagerURL: "https://example.test", CloudHTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		if strings.Contains(r.URL.String(), "private") || r.Header.Get("X-Amadeus-Token") != "" || r.Header.Get("X-Amadeus-TTL") != "" || r.URL.Query().Get("token") != "cloud" {
			t.Fatal("leaked local ticket")
		}
		return nil, context.DeadlineExceeded
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	req := httptest.NewRequest("GET", "/xiaozhi/user/info?writer_ticket=private&token=cloud&ticket=private", nil)
	req.Header.Set("X-Amadeus-Token", "private")
	req.Header.Set("X-Amadeus-TTL", "500")
	h.ServeHTTP(httptest.NewRecorder(), req)
	req.Header.Set("X-Amadeus-TTL", "0")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if attempts != 1 {
		t.Fatal(attempts)
	}
}

func TestBridgeCloudWriterAssignedOnHello(t *testing.T) {
	upgrader := websocket.Upgrader{}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("bridge_ttl") || r.URL.Query().Has("writer_ticket") {
			t.Error("local data forwarded")
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err = conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteJSON(map[string]string{"type": "hello", "session_id": "assigned"})
		_, _, _ = conn.ReadMessage()
	}))
	defer cloud.Close()
	h, err := NewHandler(Options{BackendMode: BackendModeCloud, CloudWSURL: "ws" + strings.TrimPrefix(cloud.URL, "http")})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	local := httptest.NewServer(h)
	defer local.Close()
	url := "ws" + strings.TrimPrefix(local.URL, "http") + "/xiaozhi/v1?"
	if _, resp, err := websocket.DefaultDialer.Dial(url+"bridge_ttl=0", nil); err == nil || resp.StatusCode != 408 {
		t.Fatal("expired dial")
	}
	dial := func(sid, token, ticket string) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial(url+"bridge_ttl=3000&token="+token+"&writer_ticket="+ticket, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if err = c.WriteJSON(map[string]string{"type": "hello", "session_id": sid}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	readOnly := func(c *websocket.Conn) string {
		t.Helper()
		_, _, err := c.ReadMessage()
		var closed *websocket.CloseError
		if !errors.As(err, &closed) || closed.Code != 4409 {
			t.Fatalf("not read only: %v", err)
		}
		return closed.Text
	}
	a := dial("", "one", "")
	if _, _, err = a.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if readOnly(dial("assigned", "one", "")) != "writer:1" {
		t.Fatal("missing owner")
	}
	ticket, ok := h.writers.issue(t.Context(), "assigned", 1)
	if !ok {
		t.Fatal("issue")
	}
	readOnly(dial("assigned", "two", ticket))
	b := dial("assigned", "one", ticket)
	if _, _, err = b.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if readOnly(a) != "writer:2" {
		t.Fatal("old writer not revoked")
	}
}

func TestCloudProxyPartialResponseDoesNotReplay(t *testing.T) {
	calls := 0
	body := &trackedResponse{Reader: strings.NewReader("partial")}
	req, _ := http.NewRequest("GET", "https://example.test", nil)
	rt := newCloudProxyRetryTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{Body: body}, io.EOF
	}))
	resp, err := rt.RoundTrip(req)
	if resp != nil || err == nil || calls != 1 || !body.closed {
		t.Fatal("partial body leaked or replayed")
	}
}

type trackedResponse struct {
	io.Reader
	closed bool
}

func (b *trackedResponse) Close() error { b.closed = true; return nil }
