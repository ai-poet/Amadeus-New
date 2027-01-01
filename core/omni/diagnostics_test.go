package omni

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

func TestDialRetryRedactsEndpointAndError(t *testing.T) {
	const marker = "SECRET_MARKER_12345"
	var buf bytes.Buffer
	store := diag.NewStore(t.TempDir())
	if err := store.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	diag.SetOutput(&buf)
	diag.SetStore(store)
	prev := slog.SetLogLoggerLevel(slog.LevelDebug)
	defer func() { slog.SetLogLoggerLevel(prev); diag.SetOutput(nil); diag.SetStore(nil); _ = store.Clear() }()
	calls := 0
	_, err := dialWithRetry(t.Context(), nil, "wss://example.invalid/"+marker, http.Header{"Authorization": {"Bearer " + marker}}, &DialRetryPolicy{
		MaxAttempts: 2,
		Sleep:       func(context.Context, time.Duration) error { return nil },
		DialOnce: func(_ context.Context, _ *websocket.Dialer, target string, h http.Header) (*websocket.Conn, *http.Response, error) {
			calls++
			if calls == 1 {
				return nil, nil, fmt.Errorf("timeout %s %s", target, h.Get("Authorization"))
			}
			return &websocket.Conn{}, nil, nil
		},
	})
	if err != nil || calls != 2 {
		t.Fatal(calls, err)
	}
	data, err := store.Export()
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{buf.String(), string(data)} {
		if strings.Contains(out, marker) || !strings.Contains(out, "connect_retry") || !strings.Contains(out, "latencyBucket") {
			t.Errorf("unexpected retry diagnostics %q", out)
		}
	}
}
