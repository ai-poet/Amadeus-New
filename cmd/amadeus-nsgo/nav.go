package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

// navDispatcher carries notification/tray navigation requests to the WebView
// page.
//
// Ref.Evaluate(script, nil) is a no-op in nsgo (a nil callback returns before
// running the script), so the navigation script is injected with
// Ref.InjectJavaScript and (re)sent on every page load until the page
// acknowledges it. The pending path lives here, not in the old document's
// window, so it survives a page load/reload. InjectJavaScript and the OnLoad /
// OnMessageFrom callbacks all run on the engine goroutine, so the state needs
// no locking beyond what the exported helpers add.
type navDispatcher struct {
	mu      sync.Mutex
	pending string
}

// ackOp is the bridge op the page posts (window.nsgo.postMessage) once it has
// routed a navigation request; it is answered by handleMessage without going
// through the host bridge.
const navAckEvent = "amadeus.navigate.ack"

func newNavDispatcher() *navDispatcher { return &navDispatcher{} }

// normalizeNavPath keeps in-app absolute paths only ("/reminders"); anything
// else (external URL, protocol-relative "//host", control characters) is
// rejected (returns "").
func normalizeNavPath(path string) string {
	p := strings.TrimSpace(path)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\r\n\x00") {
		return ""
	}
	return p
}

// set stores the pending path (normalized). An invalid path clears any pending
// navigation instead of sending it.
func (d *navDispatcher) set(path string) {
	d.mu.Lock()
	d.pending = normalizeNavPath(path)
	d.mu.Unlock()
}

// current returns the pending path, if any.
func (d *navDispatcher) current() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pending
}

// clear drops the pending path when the acknowledged path equals it exactly.
// An acknowledgement must name an in-app path (normalizeNavPath result); an
// empty or invalid path never clears anything.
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

// handleMessage consumes the page's navigation acknowledgement. It reports
// whether msg was such an acknowledgement (anything else is not handled).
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

// navigationScript builds the script that tells the page to route to path.
// The injected bridge script listens for the "amadeus:navigate" event (it
// updates location.hash for the hash-history router); the page's AppShell
// also routes through vue-router when the event arrives.
func navigationScript(path string) string {
	return fmt.Sprintf(`(function(){try{var p=%s;window.__AMADEUS_PENDING_NAV__=p;window.dispatchEvent(new CustomEvent("amadeus:navigate",{detail:{path:p}}));}catch(_){}})()`, jsString(path))
}

// jsString quotes s as a JavaScript string literal (single line, escapes).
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

// send injects the navigation script for the pending path (if any). It must
// be called on the engine goroutine.
func (d *navDispatcher) send(ref *core.Ref) {
	path := d.current()
	if path == "" || ref == nil {
		return
	}
	ref.InjectJavaScript(navigationScript(path))
}
