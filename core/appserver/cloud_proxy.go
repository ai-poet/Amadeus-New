package appserver

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Cloud HTTP proxy helpers (DEF-01).
//
// JSON responses from the cloud carry 64-bit Snowflake ids (e.g. alarm ids
// like 2048620013461188638). JavaScript numbers only hold 53 bits, so
// JSON.parse in the WebView truncated them ("…8638" → "…8600") and the
// alarm card's PUT/DELETE targeted a non-existent id. The proxy rewrites
// oversized integer literals in JSON responses into strings before they
// reach the browser; the frontend http.ts repeats the same protection as a
// fallback.

// maxSafeJSONIntegerDigits is the largest count of digits a JSON integer may
// have before it is stringified to survive JavaScript's 53-bit precision.
const maxSafeJSONIntegerDigits = 15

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
