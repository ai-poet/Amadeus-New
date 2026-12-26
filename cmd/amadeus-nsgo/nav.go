package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

// navDispatcher carries notification/tray/deep-link navigation requests to the
// WebView page via Ref.InjectJavaScript (Ref.Evaluate(expr, nil) is a no-op).
type navDispatcher struct {
	mu      sync.Mutex
	pending string
}

const navAckEvent = "amadeus.navigate.ack"

func newNavDispatcher() *navDispatcher { return &navDispatcher{} }

func normalizeNavPath(path string) string {
	p := strings.TrimSpace(path)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\r\n\x00") {
		return ""
	}
	return p
}

func (d *navDispatcher) set(path string) {
	d.mu.Lock()
	d.pending = normalizeNavPath(path)
	d.mu.Unlock()
}

func (d *navDispatcher) current() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pending
}

func (d *navDispatcher) clear(path string) bool {
	norm := normalizeNavPath(path)
	if norm == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pending == "" || d.pending != norm {
		return false
	}
	d.pending = ""
	return true
}

func (d *navDispatcher) handleMessage(msg string) bool {
	trimmed := strings.TrimSpace(msg)
	if !strings.HasPrefix(trimmed, "{") || !strings.Contains(trimmed, navAckEvent) {
		return false
	}
	var ack struct {
		Op   string `json:"op"`
		Args struct {
			Path string `json:"path"`
		} `json:"args"`
	}
	if err := json.Unmarshal([]byte(trimmed), &ack); err != nil || ack.Op != navAckEvent {
		return false
	}
	d.clear(ack.Args.Path)
	return true
}

func navigationScript(path string) string {
	return fmt.Sprintf(`(function(){try{var p=%s;window.__AMADEUS_PENDING_NAV__=p;window.dispatchEvent(new CustomEvent("amadeus:navigate",{detail:{path:p}}));}catch(_){}})()`, jsString(path))
}

func jsString(s string) string {
	b := make([]byte, 0, len(s)+2)
	b = append(b, '"')
	for _, r := range s {
		switch {
		case r == '"':
			b = append(b, '\\', '"')
		case r == '\\':
			b = append(b, '\\', '\\')
		case r < 0x20 || r == 0x2028 || r == 0x2029:
			b = append(b, fmt.Sprintf("\\u%04x", r)...)
		default:
			b = append(b, string(r)...)
		}
	}
	return string(append(b, '"'))
}

func (d *navDispatcher) send(ref *core.Ref) {
	path := d.current()
	if path == "" || ref == nil {
		return
	}
	ref.InjectJavaScript(navigationScript(path))
}
