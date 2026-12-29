package omni

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type dialRecorder struct {
	attempts int
	sleeps   []time.Duration
}

func (r *dialRecorder) sleep(_ context.Context, d time.Duration) error {
	r.sleeps = append(r.sleeps, d)
	return nil
}

func (r *dialRecorder) check(t *testing.T, attempts int, sleeps ...time.Duration) {
	t.Helper()
	if r.attempts != attempts || !slices.Equal(r.sleeps, sleeps) {
		t.Fatalf("attempts=%d sleeps=%v, want %d %v", r.attempts, r.sleeps, attempts, sleeps)
	}
}

func TestOmniDialRetrySucceedsAfterDNSFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var upgrader websocket.Upgrader
		conn, err := upgrader.Upgrade(w, req, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
	}))
	defer server.Close()

	var r dialRecorder
	dialer := &websocket.Dialer{}
	policy := &DialRetryPolicy{
		Sleep: r.sleep,
		DialOnce: func(ctx context.Context, d *websocket.Dialer, target string, h http.Header) (*websocket.Conn, *http.Response, error) {
			r.attempts++
			if d.HandshakeTimeout != 3*time.Second || d.NetDialContext == nil {
				t.Fatal("缺少默认握手超时或 TCP 拨号器")
			}
			if r.attempts <= 2 {
				return nil, nil, &net.DNSError{Err: "i/o timeout", Name: "maas.qianwenaiapi.com", IsTimeout: true}
			}
			return d.DialContext(ctx, target, h)
		},
	}
	client, err := Dial(context.Background(), ClientConfig{
		URL: "ws" + strings.TrimPrefix(server.URL, "http"), Dialer: dialer, Retry: policy,
	})
	if err != nil || client == nil {
		t.Fatalf("Dial failed: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	r.check(t, 3, 200*time.Millisecond, 500*time.Millisecond)
	if dialer.NetDialContext != nil || dialer.HandshakeTimeout != 0 {
		t.Fatal("修改了调用方的 dialer")
	}
}

func TestOmniDialRetryExhaustedReturnsLastError(t *testing.T) {
	var r dialRecorder
	var last *net.DNSError
	policy := &DialRetryPolicy{
		Sleep: r.sleep,
		DialOnce: func(context.Context, *websocket.Dialer, string, http.Header) (*websocket.Conn, *http.Response, error) {
			r.attempts++
			last = &net.DNSError{Err: fmt.Sprintf("DNS failure %d", r.attempts), Name: "example.invalid"}
			return nil, nil, last
		},
	}
	_, err := Dial(context.Background(), ClientConfig{Retry: policy})
	r.check(t, 3, 200*time.Millisecond, 500*time.Millisecond)
	if !errors.Is(err, last) || err.Error() != "omni: 连接上游: "+last.Error() {
		t.Fatalf("未保留最后一次 DNS 错误: %v", err)
	}
}

func TestOmniDialNoRetryOnUnauthorized(t *testing.T) {
	for _, code := range []int{401, 403} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var r dialRecorder
			policy := &DialRetryPolicy{
				Sleep: r.sleep,
				DialOnce: func(context.Context, *websocket.Dialer, string, http.Header) (*websocket.Conn, *http.Response, error) {
					r.attempts++
					resp := &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(""))}
					return nil, resp, websocket.ErrBadHandshake
				},
			}
			_, err := Dial(context.Background(), ClientConfig{Retry: policy})
			r.check(t, 1)
			want := fmt.Sprintf("omni: 上游握手失败（HTTP %d）: %v", code, websocket.ErrBadHandshake)
			if !errors.Is(err, websocket.ErrBadHandshake) || err.Error() != want {
				t.Fatalf("err=%v, want %s", err, want)
			}
		})
	}
}

func TestOmniDialNoRetryOnContextCanceled(t *testing.T) {
	start := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var r dialRecorder
	policy := &DialRetryPolicy{
		Sleep: r.sleep,
		DialOnce: func(ctx context.Context, _ *websocket.Dialer, _ string, _ http.Header) (*websocket.Conn, *http.Response, error) {
			r.attempts++
			return nil, nil, ctx.Err()
		},
	}
	_, err := Dial(ctx, ClientConfig{Retry: policy})
	r.check(t, 1)
	if elapsed := time.Since(start); !errors.Is(err, context.Canceled) || elapsed >= time.Second {
		t.Fatalf("err=%v elapsed=%v", err, elapsed)
	}
}

func TestOmniDialRetryBackoffFastForward(t *testing.T) {
	start := time.Now()
	var r dialRecorder
	policy := &DialRetryPolicy{
		Sleep: r.sleep,
		DialOnce: func(context.Context, *websocket.Dialer, string, http.Header) (*websocket.Conn, *http.Response, error) {
			r.attempts++
			return nil, nil, context.DeadlineExceeded
		},
	}
	_, err := Dial(context.Background(), ClientConfig{Retry: policy})
	r.check(t, 3, 200*time.Millisecond, 500*time.Millisecond)
	if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed >= 200*time.Millisecond {
		t.Fatalf("err=%v elapsed=%v", err, elapsed)
	}
}

func TestRetryableDialError(t *testing.T) {
	ctx := context.Background()
	for _, code := range []int{101, 301, 400, 401, 403, 404, 408, 429, 500, 503, 599, 600} {
		want := code == 408 || code == 429 || code == 500 || code == 503 || code == 599
		resp := &http.Response{StatusCode: code}
		if got := retryableDialError(ctx, errors.New("timeout"), resp); got != want {
			t.Errorf("HTTP %d retry=%v, want %v", code, got, want)
		}
	}
	for _, err := range []error{
		&net.DNSError{Err: "server misbehaving"}, context.DeadlineExceeded,
		syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ETIMEDOUT, syscall.EHOSTUNREACH, syscall.ENETUNREACH,
		errors.New("lookup"), errors.New("no such host"), errors.New("i/o timeout"), errors.New("TLS handshake timeout"),
		errors.New("connection refused"), errors.New("connection reset"), errors.New("network is unreachable"),
		// Windows（WSAECONNREFUSED/WSAECONNRESET/WSAETIMEDOUT）文案
		errors.New("dial tcp 10.0.0.5:443: connectex: No connection could be made because the target machine actively refused it."),
		errors.New("read tcp 127.0.0.1:5000->10.0.0.5:443: wsarecv: An existing connection was forcibly closed by the remote host."),
		errors.New("dial tcp 10.0.0.5:443: i/o timeout"),
		errors.New("dial tcp: lookup maas.qianwenaiapi.com: no such host"),
	} {
		if !retryableDialError(ctx, fmt.Errorf("dial: %w", err), nil) {
			t.Errorf("应重试: %v", err)
		}
	}
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if retryableDialError(expired, context.DeadlineExceeded, nil) ||
		retryableDialError(ctx, fmt.Errorf("timeout: %w", context.Canceled), &http.Response{StatusCode: 503}) ||
		retryableDialError(ctx, errors.New("invalid certificate"), nil) {
		t.Fatal("已取消、已过期或不可恢复的错误不应重试")
	}
}

// TestRetryableDialErrorWindowsMessages 单独覆盖 Windows 套接字错误文案：
// 在 Linux 上 errors.Is(err, syscall.ECONNREFUSED) 分支不会命中，必须靠文案判定。
func TestRetryableDialErrorWindowsMessages(t *testing.T) {
	ctx := context.Background()
	retryable := []string{
		"dial tcp 192.168.1.20:443: connectex: No connection could be made because the target machine actively refused it.",
		"wsarecv: An existing connection was forcibly closed by the remote host.",
		"wsaconnect: connection attempt failed",
		"dial tcp: WSAECONNREFUSED",
	}
	for _, msg := range retryable {
		if !retryableDialMessage(msg) || !retryableDialError(ctx, errors.New(msg), nil) {
			t.Errorf("应重试: %q", msg)
		}
	}
	notRetryable := []string{
		"x509: certificate signed by unknown authority",
		"tls: failed to verify certificate: x509: certificate has expired",
		"dial tcp: missing address",
	}
	for _, msg := range notRetryable {
		if retryableDialMessage(msg) || retryableDialError(ctx, errors.New(msg), nil) {
			t.Errorf("不应重试: %q", msg)
		}
	}
}

// TestOmniSessionStartRetriesRefusedDial 模拟 Windows 上 WebSocket 握手的
// connectex "actively refused it" 错误：第 1 次被拒，第 2 次建连成功。
func TestOmniSessionStartRetriesRefusedDial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var upgrader websocket.Upgrader
		conn, err := upgrader.Upgrade(w, req, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
	}))
	defer server.Close()

	var r dialRecorder
	policy := &DialRetryPolicy{
		Sleep: r.sleep,
		DialOnce: func(ctx context.Context, d *websocket.Dialer, target string, h http.Header) (*websocket.Conn, *http.Response, error) {
			r.attempts++
			if r.attempts == 1 {
				return nil, nil, errors.New("dial tcp 10.0.0.5:443: connectex: No connection could be made because the target machine actively refused it.")
			}
			return d.DialContext(ctx, target, h)
		},
	}
	client, err := Dial(context.Background(), ClientConfig{
		URL: "ws" + strings.TrimPrefix(server.URL, "http"), Retry: policy,
	})
	if err != nil || client == nil {
		t.Fatalf("Windows 拒绝连接文案应重试并成功: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	r.check(t, 2, 200*time.Millisecond)
}

func TestOmniDialRetryStopsOnSleepError(t *testing.T) {
	var r dialRecorder
	stop := errors.New("stop waiting")
	policy := &DialRetryPolicy{
		MaxAttempts: 6,
		Jitter:      time.Millisecond,
		Sleep: func(_ context.Context, d time.Duration) error {
			r.sleeps = append(r.sleeps, d)
			if len(r.sleeps) == 4 {
				return stop
			}
			return nil
		},
		DialOnce: func(context.Context, *websocket.Dialer, string, http.Header) (*websocket.Conn, *http.Response, error) {
			r.attempts++
			return nil, &http.Response{StatusCode: 503}, websocket.ErrBadHandshake
		},
	}
	_, err := Dial(context.Background(), ClientConfig{Retry: policy})
	if err != stop || r.attempts != 4 || len(r.sleeps) != 4 {
		t.Fatalf("attempts=%d sleeps=%v err=%v", r.attempts, r.sleeps, err)
	}
	for i, base := range []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second, time.Second} {
		if d := r.sleeps[i]; d < base || d >= base+policy.Jitter {
			t.Errorf("sleep[%d]=%v, want [%v, %v)", i, d, base, base+policy.Jitter)
		}
	}
}

func TestPrewarmUpstreamDNS(t *testing.T) {
	if err := PrewarmUpstreamDNS(context.Background(), "ws://127.0.0.1:31100/realtime"); err != nil {
		t.Fatal(err)
	}
	if err := PrewarmUpstreamDNS(context.Background(), "ws:///missing-host"); err == nil {
		t.Fatal("缺少主机名应返回错误")
	}
}
