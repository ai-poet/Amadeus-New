package appserver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

func TestProxyAndHTTPDiagnosticsRedactRequests(t *testing.T) {
	const marker = "SECRET_MARKER_12345"
	var buf bytes.Buffer
	store := diag.NewStore(t.TempDir())
	if err := store.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	diag.SetOutput(&buf)
	diag.SetStore(store)
	defer func() { diag.SetOutput(nil); diag.SetStore(nil); _ = store.Clear() }()
	attempts := 0
	h, err := NewHandler(Options{
		BackendMode: BackendModeCloud, CloudManagerURL: "https://example.invalid/" + marker,
		CloudHTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return nil, fmt.Errorf("%s: %w", r.URL, io.EOF)
			}
			return nil, errors.New("upstream " + marker)
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/xiaozhi/"+marker+"?token="+marker, strings.NewReader("body "+marker))
	req.Header.Set("Authorization", "Bearer "+marker)
	h.ServeHTTP(rec, req)
	if attempts != 1 || rec.Code != http.StatusBadGateway {
		t.Fatal(attempts, rec.Code)
	}
	attempts = 0
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/xiaozhi/"+marker+"?token="+marker, nil)
	req.Header.Set("Authorization", "Bearer "+marker)
	h.ServeHTTP(rec, req)
	if attempts != 2 || rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "云端服务连接失败：upstream "+marker) {
		t.Fatalf("unexpected response after %d attempts: %d %s", attempts, rec.Code, rec.Body)
	}
	_, _ = httpDiagnosticWriter{}.Write([]byte("panic: " + marker + "\nstack(" + marker + ")"))
	data, err := store.Export()
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{buf.String(), string(data)} {
		if strings.Contains(out, marker) || !strings.Contains(out, "connect_retry") || !strings.Contains(out, `"reason":"error"`) || !strings.Contains(out, `"phase":"http","reason":"server_error"`) {
			t.Fatalf("unexpected diagnostics %q", out)
		}
	}
}

func TestWSQueueDiagnosticsHaveNoFrameData(t *testing.T) {
	c := newTestClient(t, 1, true)
	var calls int
	c.debugf = func(reason string, args ...any) {
		calls++
		if reason != "write_queue_full" || len(args) != 0 {
			t.Errorf("frame data in hook %q %v", reason, args)
		}
	}
	if err := c.enqueueOutbound(wsOutbound{data: []byte("SECRET_MARKER_12345")}); !errors.Is(err, errWSWriteQueueFull) || calls != 1 {
		t.Fatal(err, calls)
	}
}
