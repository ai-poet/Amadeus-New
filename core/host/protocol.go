// Package host implements the pure-Go WebView bridge protocol, origin checks,
// X-Amadeus-Token authentication helpers, and system capability snapshots.
package host

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// FormatVersion is the wire protocol version shared between Go and window.__AMADEUS_NATIVE__.
const FormatVersion = 1

// Request is an inbound bridge op call posted from the WebView page.
type Request struct {
	ctx     context.Context
	page    *bridgePage
	Ticket  string `json:"ticket,omitempty"`
	Account string `json:"account,omitempty"`
	UIProof string `json:"uiProof,omitempty"`
	localUI bool
	remote  bool
	ID      string          `json:"id"`
	Op      string          `json:"op"`
	Args    json.RawMessage `json:"args,omitempty"`
}

// Response is an outbound bridge reply or unsolicited event pushed to the page.
type Response struct {
	ID     string     `json:"id,omitempty"`
	OK     bool       `json:"ok"`
	Result any        `json:"result,omitempty"`
	Error  *ErrorBody `json:"error,omitempty"`
	Source string     `json:"source,omitempty"`
	Event  string     `json:"event,omitempty"`
	Data   any        `json:"data,omitempty"`
}

// ErrorBody describes a structured bridge failure.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// NewToken generates a 32-byte cryptographically random hex token (64 chars).
func NewToken() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// CheckToken validates X-Amadeus-Token for mutating HTTP requests.
// GET and HEAD are read-only and always permitted. An empty configured token
// fails closed: every non-GET request is refused until a token is set.
func CheckToken(r *http.Request, token string) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if token == "" {
		return false
	}
	got := r.Header.Get("X-Amadeus-Token")
	if len(got) != len(token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// TokenMiddleware guards non-GET endpoints with X-Amadeus-Token.
func TokenMiddleware(next http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !CheckToken(r, token) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 401,
				"msg":  "invalid or missing X-Amadeus-Token",
				"data": nil,
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AllowedURL checks that raw uses a safe external link scheme (http, https,
// mailto, tel, or Apple's itms-apps store link).
func AllowedURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto", "tel", "itms-apps":
		return u.Opaque != "" || u.Host != "" || u.Path != ""
	default:
		return false
	}
}
