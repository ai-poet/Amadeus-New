// Package memory implements the private v2 long-term document store.
package memory

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ai-poet/amadeus-system-new/contracts"
)

type Object = map[string]any
type Code string

func (c Code) Error() string { return string(c) }
func Error(code Code) Object {
	return Object{"ok": false, "code": string(code), "message": string(code), "retryable": code == "BUSY" || code == "NOT_READY"}
}

var pathRE = regexp.MustCompile(`^memories/(user|notes|topics/[a-z0-9][a-z0-9_-]{0,63})\.md$`)
var reserved = regexp.MustCompile(`/(con|prn|aux|nul|com[1-9]|lpt[1-9])\.md$`)

func PathAllowed(p string) bool { return pathRE.MatchString(p) && !reserved.MatchString(p) }
func topic(p string) bool       { return strings.HasPrefix(p, "memories/topics/") }

// encoding/json replaces malformed UTF-16 escapes with U+FFFD. Reject them
// before decoding while still accepting a genuine escaped replacement character.
func validEscapes(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) || raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		u, e := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if e != nil {
			return false
		}
		i += 4
		if !utf16.IsSurrogate(rune(u)) {
			continue
		}
		if u >= 0xdc00 || i+6 >= len(raw) || string(raw[i+1:i+3]) != "\\u" {
			return false
		}
		low, e := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if e != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

// All tool arguments are scalar. Decode tokens before maps can collapse duplicate keys.
func Parse(name string, raw json.RawMessage) (Object, Code) {
	if len(raw) > 512<<10 {
		return nil, "TOO_LARGE"
	}
	if !utf8.Valid(raw) || !validEscapes(raw) || !contracts.IsTool(name) {
		return nil, "INVALID_ARGUMENT"
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return nil, "INVALID_ARGUMENT"
	}
	a := Object{}
	for d.More() {
		key, e := d.Token()
		k, ok := key.(string)
		if e != nil || !ok {
			return nil, "INVALID_ARGUMENT"
		}
		if _, dup := a[k]; dup {
			return nil, "INVALID_ARGUMENT"
		}
		v, e := d.Token()
		if e != nil {
			return nil, "INVALID_ARGUMENT"
		}
		switch x := v.(type) {
		case json.Number:
			n, err := x.Int64()
			if err != nil || n < 0 || n > 1<<53-1 {
				return nil, "INVALID_ARGUMENT"
			}
			v = float64(n)
		case string:
		default:
			return nil, "INVALID_ARGUMENT"
		}
		a[k] = v
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return nil, "INVALID_ARGUMENT"
	}
	if _, e := d.Token(); e != io.EOF {
		return nil, "INVALID_ARGUMENT"
	}
	for _, key := range []string{"path", "to"} {
		if p, ok := a[key].(string); ok && (!PathAllowed(p) || ((name == "memory_delete" || name == "memory_rename") && !topic(p))) {
			return nil, "PATH_DENIED"
		}
	}
	if s, ok := a["content"].(string); ok {
		if len(s) > 65536 || name == "memory_append" && len(s) > 8192 {
			return nil, "TOO_LARGE"
		}
		path, _ := a["path"].(string)
		if strings.TrimSpace(s) == "" || strings.HasPrefix(s, "\uFEFF") || name == "memory_append" && !topic(path) && strings.ContainsAny(s, "\r\n") {
			return nil, "INVALID_ARGUMENT"
		}
	}
	if q, ok := a["query"].(string); ok && strings.TrimSpace(q) == "" {
		return nil, "INVALID_ARGUMENT"
	}
	if !contracts.ValidInput(name, a) {
		return nil, "INVALID_ARGUMENT"
	}
	return a, ""
}

func checkBody(path, text string) Code {
	if len(text) > 65536 {
		return "TOO_LARGE"
	}
	if topic(path) {
		return ""
	}
	limit := 2000
	if path == "memories/user.md" {
		limit = 1200
	}
	if len(utf16.Encode([]rune(text))) > limit {
		return "TOO_LARGE"
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if seen[line] {
			return "DUPLICATE"
		}
		seen[line] = true
	}
	return ""
}
