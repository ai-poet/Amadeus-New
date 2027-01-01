package appserver

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestNewCloudHTTPTransportConfig(t *testing.T) {
	tr := NewCloudHTTPTransport()
	if tr.DialContext == nil {
		t.Fatal("DialContext 未设置")
	}
	if tr.TLSHandshakeTimeout <= 0 || tr.TLSHandshakeTimeout > 15*time.Second {
		t.Fatalf("TLSHandshakeTimeout=%v", tr.TLSHandshakeTimeout)
	}
	if tr.ResponseHeaderTimeout <= 0 {
		t.Fatalf("ResponseHeaderTimeout=%v", tr.ResponseHeaderTimeout)
	}
	if tr.IdleConnTimeout < 30*time.Second || tr.IdleConnTimeout > 90*time.Second {
		t.Fatalf("IdleConnTimeout=%v, 期望 30~90s 之间（缩短空闲复用）", tr.IdleConnTimeout)
	}
	// 桌面环境代理必须仍然生效（不能写死 nil）。
	if tr.Proxy == nil {
		t.Fatal("Proxy 未设置（应使用 http.ProxyFromEnvironment）")
	}
}

func TestSanitizeCloudJSONBody(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "64位雪花id字符串化",
			in:   `{"code":0,"data":[{"id":2048620013461188638,"message":"起床"}]}`,
			want: `{"code":0,"data":[{"id":"2048620013461188638","message":"起床"}]}`,
		},
		{
			name: "15位以内保持数字",
			in:   `{"id":123456789012345,"code":0}`,
			want: `{"id":123456789012345,"code":0}`,
		},
		{
			name: "16位起字符串化",
			in:   `{"id":1234567890123456}`,
			want: `{"id":"1234567890123456"}`,
		},
		{
			name: "负数",
			in:   `{"v":-9223372036854775808}`,
			want: `{"v":"-9223372036854775808"}`,
		},
		{
			name: "小数和指数不改",
			in:   `{"a":1.234567890123456789,"b":1.23e100,"c":2048620013461188638.5}`,
			want: `{"a":1.234567890123456789,"b":1.23e100,"c":2048620013461188638.5}`,
		},
		{
			name: "字符串内部数字不改",
			in:   `{"msg":"id 2048620013461188638 和 \"2048620013461188638\""}`,
			want: `{"msg":"id 2048620013461188638 和 \"2048620013461188638\""}`,
		},
		{
			name: "转义引号后紧跟数字字段",
			in:   `{"msg":"a\"b","id":2048620013461188638}`,
			want: `{"msg":"a\"b","id":"2048620013461188638"}`,
		},
		{
			name: "非JSON原样返回",
			in:   `not json 2048620013461188638`,
			want: `not json 2048620013461188638`,
		},
		{
			name: "顶层数组",
			in:   `[{"id":2048620013461188638},2048620013461188639]`,
			want: `[{"id":"2048620013461188638"},"2048620013461188639"]`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(sanitizeCloudJSONBody([]byte(tc.in))); got != tc.want {
				t.Fatalf("sanitize(%s)\n got=%s\nwant=%s", tc.in, got, tc.want)
			}
		})
	}
	// 输出仍是合法 JSON，且该字段字符串值完整保留 19 位。
	out := sanitizeCloudJSONBody([]byte(`{"data":{"id":2048620013461188638}}`))
	if string(out) != `{"data":{"id":"2048620013461188638"}}` {
		t.Fatalf("out=%s", out)
	}
}

func TestCloudProxyStringifiesSnowflakeAlarmID(t *testing.T) {
	const body = `{"code":0,"msg":"","data":[{"id":2048620013461188638,"deviceId":"aa:bb","hour":7,"minute":0,"message":"起床","enabled":true,"source":"manual"}]}`
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})
	h, err := NewHandler(Options{
		BackendMode:        BackendModeCloud,
		CloudManagerURL:    "https://cloud.example/xiaozhi",
		CloudHTTPTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/xiaozhi/alarm/device/aa:bb", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"id":"2048620013461188638"`) {
		t.Fatalf("alarm id 未字符串化: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"id":2048620013461188638`) {
		t.Fatalf("alarm id 仍是裸数字: %s", rec.Body.String())
	}
}

func TestCloudProxySanitizesWithRealHTTPResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"code":0,"msg":"","data":{"id":2048620013461188638}}`))
	}))
	defer upstream.Close()
	h, err := NewHandler(Options{
		BackendMode:     BackendModeCloud,
		CloudManagerURL: upstream.URL + "/xiaozhi",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/xiaozhi/alarm/list", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"2048620013461188638"`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCloudProxyRetriesOnceOnConnectionReset(t *testing.T) {
	var attempts atomic.Int32
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		n := attempts.Add(1)
		if n == 1 {
			// 空闲连接被对端/中间设备重置：EOF 或 connection reset。
			return nil, &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"code":0,"msg":"","data":{"ok":true}}`)),
			Request:    req,
		}, nil
	})
	h, err := NewHandler(Options{
		BackendMode:        BackendModeCloud,
		CloudManagerURL:    "https://cloud.example/xiaozhi",
		CloudHTTPTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/xiaozhi/user/info", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("GET after reset: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("GET attempts=%d, want 2 (retry once)", got)
	}

	// 写入即使能重读也不能重发。
	attempts.Store(0)
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/xiaozhi/alarm", strings.NewReader(`{"hour":7}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("POST after reset: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("POST attempts=%d, want 1", got)
	}
}

func TestCloudProxyNoRetryOnNonTransientError(t *testing.T) {
	var attempts atomic.Int32
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, errors.New("x509: certificate signed by unknown authority")
	})
	h, err := NewHandler(Options{
		BackendMode:        BackendModeCloud,
		CloudManagerURL:    "https://cloud.example/xiaozhi",
		CloudHTTPTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/xiaozhi/user/info", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d, want 502", rec.Code)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts=%d, want 1 (不重试不可恢复错误)", got)
	}
	if !strings.Contains(rec.Body.String(), "云端服务连接失败") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

func TestCloudProxyRetriesAtMostOnce(t *testing.T) {
	var attempts atomic.Int32
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, io.EOF
	})
	h, err := NewHandler(Options{
		BackendMode:        BackendModeCloud,
		CloudManagerURL:    "https://cloud.example/xiaozhi",
		CloudHTTPTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/xiaozhi/user/info", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d, want 502", rec.Code)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts=%d, want 2 (最多重试一次)", got)
	}
}

func TestCloudProxyPartialReadNotRetried(t *testing.T) {
	var attempts atomic.Int32
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, io.ErrUnexpectedEOF
	})
	h, err := NewHandler(Options{
		BackendMode:        BackendModeCloud,
		CloudManagerURL:    "https://cloud.example/xiaozhi",
		CloudHTTPTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.CloseAll()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/xiaozhi/user/info", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d, want 502", rec.Code)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts=%d, want 1 (部分读取)", got)
	}
}

func TestCloudProxyReplayableRules(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://cloud.example/x", strings.NewReader("{}"))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("{}")), nil }
	if proxyRequestReplayable(req) {
		t.Fatal("带 GetBody 的 POST 不应重放")
	}
	req2, _ := http.NewRequest(http.MethodPost, "https://cloud.example/x", nil)
	if proxyRequestReplayable(req2) {
		t.Fatal("无 GetBody 的 POST 不应重放")
	}
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		r, _ := http.NewRequest(m, "https://cloud.example/x", nil)
		if !proxyRequestReplayable(r) {
			t.Fatalf("%s 应可重放", m)
		}
	}
	for _, err := range []error{
		io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.EPIPE,
		errors.New("read tcp: connection reset by peer"), errors.New("write: broken pipe"),
		errors.New("wsarecv: An existing connection was forcibly closed by the remote host."),
	} {
		if !isTransientProxyError(err) {
			t.Errorf("应视为可重试: %v", err)
		}
	}
	for _, err := range []error{errors.New("x509: bad certificate"), errors.New("invalid URL")} {
		if isTransientProxyError(err) {
			t.Errorf("不应重试: %v", err)
		}
	}
}
