package appserver

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Cloud HTTP proxy helpers (DEF-01/DEF-02).
//
// 1. NewCloudHTTPTransport builds the dedicated transport used when the local
//    appserver forwards /xiaozhi/* to the cloud manager. The net/http default
//    transport reuses idle keep-alive connections; a middlebox or the cloud
//    gateway closing an idle connection around the same moment a request is
//    written surfaces as "EOF"/"connection reset by peer" and the old code
//    turned that into an immediate 502. Shorter idle lifetime plus retry-once
//    on idempotent requests (see cloudProxyRetryTransport) removes the most
//    common cause.
// 2. JSON responses from the cloud carry 64-bit Snowflake ids (e.g. alarm
//    ids like 2048620013461188638). JavaScript numbers only hold 53 bits, so
//    JSON.parse in the WebView truncated them ("…8638" → "…8600") and the
//    alarm card's PUT/DELETE targeted a non-existent id. The proxy rewrites
//    oversized integer literals in JSON responses into strings before they
//    reach the browser; the frontend http.ts repeats the same protection as a
//    fallback.

const (
	cloudDialTimeout           = 10 * time.Second
	cloudTLSHandshakeTimeout   = 10 * time.Second
	cloudResponseHeaderTimeout = 20 * time.Second
	cloudIdleConnTimeout       = 60 * time.Second
	cloudExpectContinueTimeout = 1 * time.Second
	cloudIdleConnsPerHost      = 16
)

// maxSafeJSONIntegerDigits is the largest count of digits a JSON integer may
// have before it is stringified to survive JavaScript's 53-bit precision.
const maxSafeJSONIntegerDigits = 15

// NewCloudHTTPTransport returns a transport tuned for proxying cloud HTTP
// calls: it honours the desktop environment proxy (HTTP_PROXY/HTTPS_PROXY),
// bounds dial/TLS/response-header timeouts, and recycles idle connections
// well before a typical gateway idle timeout.
func NewCloudHTTPTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: cloudDialTimeout, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   cloudIdleConnsPerHost,
		IdleConnTimeout:       cloudIdleConnTimeout,
		TLSHandshakeTimeout:   cloudTLSHandshakeTimeout,
		ExpectContinueTimeout: cloudExpectContinueTimeout,
		ResponseHeaderTimeout: cloudResponseHeaderTimeout,
	}
}

// cloudProxyRetryTransport retries a proxied request once when the upstream
// drops the connection (EOF / reset / broken pipe) before a response arrives.
// Idempotent methods (GET/HEAD/OPTIONS) are always retried; a non-idempotent
// POST/PUT/DELETE with a small buffered body (GetBody set by
// replayableCloudBody) is also retried once — a reset on a reused idle
// connection happens before the upstream ever reads the request, so replaying
// it does not duplicate a side effect in practice.
type cloudProxyRetryTransport struct {
	base   http.RoundTripper
	logged func(format string, args ...any)
}

func newCloudProxyRetryTransport(base http.RoundTripper) *cloudProxyRetryTransport {
	if base == nil {
		base = NewCloudHTTPTransport()
	}
	return &cloudProxyRetryTransport{base: base, logged: log.Printf}
}

func (t *cloudProxyRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil || !isTransientProxyError(err) || req.Context().Err() != nil {
		return resp, err
	}
	if !proxyRequestReplayable(req) {
		return resp, err
	}
	// Drain/close the failed attempt's body (if any) before replaying.
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	retryReq := req.Clone(req.Context())
	if req.Body != nil && req.GetBody != nil {
		body, gErr := req.GetBody()
		if gErr != nil {
			return resp, err
		}
		retryReq.Body = body
	}
	if t.logged != nil {
		t.logged("amadeus appserver: 云端代理 %s %s 连接被重置（%v），重试一次", req.Method, req.URL.Path, err)
	}
	return t.base.RoundTrip(retryReq)
}

// cloudProxyMaxReplayBody caps how much of a request body the proxy buffers so
// a non-idempotent POST whose connection was reset before reaching the
// upstream can be replayed once. Larger bodies (uploads) are never buffered
// and never retried.
const cloudProxyMaxReplayBody = 1 << 20

// proxyRequestReplayable reports whether a failed request can be sent again
// without duplicating a side effect. GET/HEAD/OPTIONS are always replayable;
// POST/PUT/DELETE are replayable when their body was buffered (outgoing.GetBody
// is set in handleCloudHTTP, and again here for non-nil buffered bodies),
// because the reset happened on a connection the upstream had not processed.
func proxyRequestReplayable(req *http.Request) bool {
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return req.GetBody != nil
}

// replayableCloudBody wraps an outgoing request body so it can be replayed
// once: bodies up to cloudProxyMaxReplayBody are buffered and replayed via
// GetBody; larger bodies keep GetBody nil and are never retried.
func replayableCloudBody(req *http.Request) {
	if req.Body == nil || req.GetBody != nil {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, cloudProxyMaxReplayBody+1))
	if err != nil || len(raw) > cloudProxyMaxReplayBody {
		// Oversized or unreadable body: carry the buffered prefix plus the
		// unread remainder forward and keep GetBody nil (never retried).
		rest := struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(raw), req.Body), req.Body}
		req.Body = rest
		return
	}
	_ = req.Body.Close()
	req.ContentLength = int64(len(raw))
	req.Body = io.NopCloser(bytes.NewReader(raw))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
}

// isTransientProxyError reports EOF / connection reset / broken pipe style
// failures where the upstream/proxy dropped a connection before answering.
func isTransientProxyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		msg := strings.ToLower(opErr.Error())
		if strings.Contains(msg, "use of closed network connection") {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, hint := range []string{
		"connection reset by peer", "broken pipe", "unexpected eof",
		"forcibly closed", "connection aborted", "wsarecv", "server closed idle connection",
	} {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

// sanitizeCloudJSONBody rewrites oversized integer literals in a JSON document
// into JSON strings so the browser's JSON.parse keeps all 64 bits (DEF-01).
// It is a byte-level, string-aware pass: bytes inside string literals are
// copied verbatim (escapes respected), and a number token is only touched when
// it is a plain integer (digits only — no fraction/exponent) and has more
// than maxSafeJSONIntegerDigits digits (leading zeros are not valid JSON
// numbers anyway). Non-JSON input is returned unchanged.
func sanitizeCloudJSONBody(data []byte) []byte {
	if !bytes.ContainsAny(data, "0123456789") {
		return data
	}
	if !looksLikeJSON(data) {
		return data
	}
	var out bytes.Buffer
	out.Grow(len(data) + 64)
	inString := false
	escaped := false
	for i := 0; i < len(data); {
		c := data[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			i++
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			i++
			continue
		}
		if c == '-' || (c >= '0' && c <= '9') {
			// Scan the whole number token (may include '-', digits, '.', e/E, signs).
			j := i + 1
			for j < len(data) {
				d := data[j]
				if (d >= '0' && d <= '9') || d == '.' || d == 'e' || d == 'E' || d == '+' || d == '-' {
					j++
					continue
				}
				break
			}
			tok := data[i:j]
			if isOversizedJSONInteger(tok) {
				out.WriteByte('"')
				out.Write(tok)
				out.WriteByte('"')
			} else {
				out.Write(tok)
			}
			i = j
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.Bytes()
}

// looksLikeJSON is a cheap check that the payload is an object or array.
func looksLikeJSON(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return false
	}
	return trimmed[0] == '{' || trimmed[0] == '['
}

// isOversizedJSONInteger reports whether a JSON number token is a plain
// integer (no fraction, no exponent) with more digits than JS can represent
// exactly.
func isOversizedJSONInteger(tok []byte) bool {
	start := 0
	if len(tok) > 0 && tok[0] == '-' {
		start = 1
	}
	digits := 0
	for k := start; k < len(tok); k++ {
		c := tok[k]
		if c < '0' || c > '9' {
			return false // fraction or exponent: leave it alone
		}
		digits++
	}
	return digits > maxSafeJSONIntegerDigits
}

// sanitizeCloudResponse modifies an upstream JSON response body in place,
// stringifying oversized integer ids. Non-JSON content types are untouched.
func sanitizeCloudResponse(resp *http.Response) error {
	if resp == nil || resp.Body == nil {
		return nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "json") {
		return nil
	}
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	clean := sanitizeCloudJSONBody(raw)
	resp.Body = io.NopCloser(bytes.NewReader(clean))
	resp.ContentLength = int64(len(clean))
	resp.Header.Set("Content-Length", strconv.Itoa(len(clean)))
	return nil
}
