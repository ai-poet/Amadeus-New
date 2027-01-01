package appserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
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

// Only this layer spends the retry budget. A replayable byte stream says
// nothing about whether an upstream write has already taken effect.
type cloudProxyRetryTransport struct {
	base http.RoundTripper
}

func newCloudProxyRetryTransport(base http.RoundTripper) *cloudProxyRetryTransport {
	if base == nil {
		base = NewCloudHTTPTransport()
	}
	return &cloudProxyRetryTransport{base: base}
}

type cloudBudgetKey struct{}
type cloudBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cloudBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func (t *cloudProxyRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	ctx, cancel := context.WithTimeout(req.Context(), cloudResponseHeaderTimeout)
	canRetry := proxyRequestReplayable(req) && ctx.Value(cloudBudgetKey{}) == nil
	outgoing := req.Clone(context.WithValue(ctx, cloudBudgetKey{}, true))
	replayableCloudBody(outgoing)
	resp, err := t.base.RoundTrip(outgoing)
	// A partial header/body, cancellation or timeout consumes the entire budget.
	var timeout net.Error
	if canRetry && resp == nil && err != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) &&
		!errors.Is(err, context.DeadlineExceeded) && !(errors.As(err, &timeout) && timeout.Timeout()) &&
		!errors.Is(err, io.ErrUnexpectedEOF) && !strings.Contains(strings.ToLower(err.Error()), "unexpected eof") && isTransientProxyError(err) {
		diag.Warn("proxy", "connect_retry")
		resp, err = t.base.RoundTrip(outgoing.Clone(outgoing.Context()))
	}
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if resp != nil && err != nil {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		resp = nil
	}
	if resp != nil && resp.Body != nil {
		resp.Body = cloudBody{resp.Body, cancel}
	} else {
		cancel()
	}
	return resp, err
}

// This was the buffering cutoff. Neither side of it grants replay permission.
const cloudProxyMaxReplayBody = 1 << 20

func proxyRequestReplayable(req *http.Request) bool {
	return (req.Method == http.MethodGet || req.Method == http.MethodHead || req.Method == http.MethodOptions) &&
		(req.Body == nil || req.Body == http.NoBody) && req.ContentLength == 0
}

// Do not pre-read uploads, including unknown-length streams. net/http itself
// treats Idempotency-Key as an invitation to replay on a reused connection.
func replayableCloudBody(req *http.Request) {
	if !proxyRequestReplayable(req) {
		req.GetBody = nil
		req.Header.Del("Idempotency-Key")
		req.Header.Del("X-Idempotency-Key")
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
