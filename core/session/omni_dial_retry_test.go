package session

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestOmniSessionStartRetriesRefusedDial(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := "ws://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	attempts := 0
	session, err := NewOmniSession(OmniSessionConfig{
		Upstream: omni.ClientConfig{
			URL: target,
			Retry: &omni.DialRetryPolicy{
				Backoff: []time.Duration{time.Millisecond},
				DialOnce: func(ctx context.Context, d *websocket.Dialer, url string, h http.Header) (*websocket.Conn, *http.Response, error) {
					attempts++
					return d.DialContext(ctx, url, h)
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	err = session.Start(context.Background())
	refused := err != nil && (errors.Is(err, syscall.ECONNREFUSED) ||
		strings.Contains(strings.ToLower(err.Error()), "connection refused") ||
		strings.Contains(strings.ToLower(err.Error()), "actively refused it"))
	if attempts != 3 || !refused || !strings.HasPrefix(err.Error(), "omni: 连接上游: ") {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}
