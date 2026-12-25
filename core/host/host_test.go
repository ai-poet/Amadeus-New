package host

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/host/system"
)

type fakeBackend struct {
	lastNotify NotifyRequest
	shown      bool
	clipboard  string
	lastURL    string
	keepAwake  bool
	failErr    error
	caps       CapabilitiesSnapshot
}

func (f *fakeBackend) Notify(req NotifyRequest) (bool, error) {
	if f.failErr != nil {
		return false, f.failErr
	}
	f.lastNotify = req
	return f.shown, nil
}
func (f *fakeBackend) NotificationPermission() (string, error)        { return "granted", f.failErr }
func (f *fakeBackend) RequestNotificationPermission() (string, error) { return "granted", f.failErr }
func (f *fakeBackend) PermissionStatus(name string) (string, error)   { return "not-gated", f.failErr }
func (f *fakeBackend) RequestPermission(name string) (string, error)  { return "granted", f.failErr }
func (f *fakeBackend) OpenPermissionSettings(name string) (bool, error) {
	return true, f.failErr
}
func (f *fakeBackend) OpenURL(u string) (bool, error) {
	if f.failErr != nil {
		return false, f.failErr
	}
	f.lastURL = u
	return true, nil
}
func (f *fakeBackend) ClipboardRead() (string, error) { return f.clipboard, f.failErr }
func (f *fakeBackend) ClipboardWrite(text string) error {
	if f.failErr != nil {
		return f.failErr
	}
	f.clipboard = text
	return nil
}
func (f *fakeBackend) KeepAwake(on bool) error {
	if f.failErr != nil {
		return f.failErr
	}
	f.keepAwake = on
	return nil
}
func (f *fakeBackend) Capabilities() CapabilitiesSnapshot { return f.caps }

func TestBridgeOriginOpsAndErrors(t *testing.T) {
	fb := &fakeBackend{
		clipboard: "hello clip",
		caps: CapabilitiesSnapshot{
			Version:  1,
			Platform: "linux",
			Capabilities: CapabilitiesMap{
				Bridge: BridgeCap{Version: 1, Ops: SupportedBridgeOps()},
			},
			Permissions: map[string]string{"notifications": "granted"},
		},
	}
	var sent [][]byte
	b := NewBridge(BridgeOptions{
		Host: fb,
		Send: func(msg []byte) { sent = append(sent, msg) },
	})

	// Disallowed origin dropped.
	if rep, ok := b.HandleMessage("https://evil.example", `{"id":"1","op":"clipboard.read"}`); ok || rep != nil {
		t.Fatalf("expected non-loopback origin to be dropped, got %s", rep)
	}
	// Invalid JSON or missing ID dropped without panic.
	if _, ok := b.HandleMessage("http://127.0.0.1:39200", `{bad`); ok {
		t.Fatal("invalid JSON should not reply")
	}
	if _, ok := b.HandleMessage("http://127.0.0.1:39200", `{"op":"clipboard.read"}`); ok {
		t.Fatal("missing id should not reply")
	}

	origin := "http://127.0.0.1:39200"
	call := func(reqJSON string) Response {
		rep, ok := b.HandleMessage(origin, reqJSON)
		if !ok {
			t.Fatalf("expected reply for %s", reqJSON)
		}
		var out Response
		if err := json.Unmarshal(rep, &out); err != nil {
			t.Fatalf("unmarshal reply: %v (%s)", err, rep)
		}
		if out.Source != "bridge" {
			t.Fatalf("expected source=bridge, got %+v", out)
		}
		return out
	}

	// Notify
	r := call(`{"id":"r1","op":"notify","args":{"title":"T","body":"B"}}`)
	if !r.OK || fb.lastNotify.Title != "T" || fb.lastNotify.Body != "B" || fb.lastNotify.ID != "amadeus:bridge:r1" {
		t.Fatalf("notify failed: %+v req=%+v", r, fb.lastNotify)
	}
	// Clipboard write + read
	r = call(`{"id":"r2","op":"clipboard.write","args":{"text":"copied"}}`)
	if !r.OK || fb.clipboard != "copied" {
		t.Fatalf("clipboard.write failed: %+v", r)
	}
	r = call(`{"id":"r3","op":"clipboard.read"}`)
	if !r.OK {
		t.Fatalf("clipboard.read failed: %+v", r)
	}
	// Permissions
	if !call(`{"id":"r4","op":"notification.permission"}`).OK ||
		!call(`{"id":"r5","op":"notification.request"}`).OK ||
		!call(`{"id":"r6","op":"permission.status","args":{"name":"microphone"}}`).OK ||
		!call(`{"id":"r7","op":"permission.request","args":{"name":"camera"}}`).OK ||
		!call(`{"id":"r8","op":"permission.openSettings","args":{"name":"notifications"}}`).OK {
		t.Fatal("permission ops failed")
	}
	badPerm := call(`{"id":"r9","op":"permission.status","args":{"name":"bogus"}}`)
	if badPerm.OK || badPerm.Error == nil || badPerm.Error.Code != "invalid_args" {
		t.Fatalf("expected invalid_args for bogus permission: %+v", badPerm)
	}
	// OpenURL allowed vs blocked
	if !call(`{"id":"r10","op":"openUrl","args":{"url":"https://example.com"}}`).OK || fb.lastURL != "https://example.com" {
		t.Fatal("openUrl https failed")
	}
	badURL := call(`{"id":"r11","op":"openUrl","args":{"url":"javascript:alert(1)"}}`)
	if badURL.OK || badURL.Error == nil || badURL.Error.Code != "denied" {
		t.Fatalf("javascript URL must be denied: %+v", badURL)
	}
	// KeepAwake
	if !call(`{"id":"r12","op":"keepAwake","args":{"on":true}}`).OK || !fb.keepAwake {
		t.Fatal("keepAwake failed")
	}
	// Capabilities
	if !call(`{"id":"r13","op":"system.capabilities"}`).OK {
		t.Fatal("system.capabilities failed")
	}
	// Unknown / P3-P1 op -> unsupported
	unk := call(`{"id":"r14","op":"camera.takePhoto"}`)
	if unk.OK || unk.Error == nil || unk.Error.Code != "unsupported" {
		t.Fatalf("expected unsupported op, got %+v", unk)
	}
	// Backend error maps cleanly
	fb.failErr = errors.New("boom")
	failed := call(`{"id":"r15","op":"clipboard.read"}`)
	if failed.OK || failed.Error == nil || failed.Error.Message != "boom" {
		t.Fatalf("expected backend error, got %+v", failed)
	}
	if len(sent) != 15 {
		t.Fatalf("expected 15 Send calls, got %d", len(sent))
	}
}

func TestTokenMiddlewareAndCapabilitiesJSONShape(t *testing.T) {
	tok, err := NewToken()
	if err != nil || len(tok) != 64 {
		t.Fatalf("NewToken = %q, err=%v", tok, err)
	}
	h := TokenMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), tok)

	// GET passes without token.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/system/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET without token = %d, want 200", rec.Code)
	}

	// POST without token -> 401.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/system/reminders", nil))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":401`) {
		t.Fatalf("POST without token = %d %s", rec.Code, rec.Body.String())
	}

	// POST with wrong token -> 401.
	req := httptest.NewRequest(http.MethodPost, "/api/system/reminders", nil)
	req.Header.Set("X-Amadeus-Token", "wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST wrong token = %d, want 401", rec.Code)
	}

	// POST with valid token -> 200.
	req = httptest.NewRequest(http.MethodPost, "/api/system/reminders", nil)
	req.Header.Set("X-Amadeus-Token", tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST valid token = %d, want 200", rec.Code)
	}

	// Verify CapabilitiesSnapshot JSON keys.
	snap := CapabilitiesSnapshot{
		Version:  1,
		Platform: PlatformName("linux"),
		Capabilities: CapabilitiesMap{
			ScreenCapture: ScreenCaptureCap{Supported: false, Enabled: true, Permission: "not-gated", Modes: []string{}, FPS: 2, MaxWidth: 1280, JPEGQuality: 70, Reason: "P3-P1 未交付"},
			InputControl:  InputControlCap{Supported: false, Enabled: false, Permission: "unavailable", Hotkey: "mod+shift+Escape", HotkeyState: "unsupported", Reason: "P3-P2 未交付", MaxActionsPerMinute: 30, Scope: "fullscreen", ConfirmDangerous: true},
			Reminders:     RemindersCap{Supported: true, Enabled: true, Sound: true, Count: 1, Permission: "granted"},
			Notification:  NotificationCap{Permission: "granted"},
			MCP:           MCPCap{Enabled: true, Initialized: true, Tools: 3, ServerName: "amadeus-nsgo", ServerVersion: "1.0.0", ProtocolVersion: "2025-06-18"},
			Bridge:        BridgeCap{Version: 1, Ops: SupportedBridgeOps()},
		},
		Permissions: map[string]string{"notifications": "granted"},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"screenCapture"`, `"inputControl"`, `"reminders"`, `"notification"`, `"mcp"`, `"bridge"`, `"permissions"`, `"platform":"linux"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("snapshot JSON missing %s: %s", key, raw)
		}
	}
}

func TestNewReminderHostAdapter(t *testing.T) {
	fb := &fakeBackend{shown: true}
	rh := NewReminderHost(fb)
	if err := rh.Notify(system.Notification{ID: "amadeus:reminder:1", Title: "提醒", Body: "喝水", Silent: true, SoundName: "message-new-instant"}); err != nil {
		t.Fatal(err)
	}
	if fb.lastNotify.ID != "amadeus:reminder:1" || fb.lastNotify.Body != "喝水" || !fb.lastNotify.Silent || fb.lastNotify.SoundName != "message-new-instant" {
		t.Fatalf("adapter did not forward full Notify payload (Silent/SoundName): %+v", fb.lastNotify)
	}
	// A notification the system did not take (shown=false) must surface as an error.
	fb.shown = false
	if err := rh.Notify(system.Notification{ID: "amadeus:reminder:2", Title: "提醒", Body: "喝水"}); err == nil {
		t.Fatal("adapter must return an error when the OS did not take the notification")
	}
	fb.shown = true
	if err := rh.ClipboardWrite("abc"); err != nil {
		t.Fatal(err)
	}
	if got, err := rh.ClipboardRead(); err != nil || got != "abc" {
		t.Fatalf("adapter clipboard = %q, err=%v", got, err)
	}
	if err := rh.OpenURL("https://example.com"); err != nil || fb.lastURL != "https://example.com" {
		t.Fatalf("adapter OpenURL err=%v url=%q", err, fb.lastURL)
	}
}

func TestBridgeOriginMatchingIsStrict(t *testing.T) {
	b := NewBridge(BridgeOptions{})
	for _, origin := range []string{
		"http://127.0.0.1:39200",
		"http://127.0.0.1:1",
		"http://localhost:39200",
		"http://LOCALHOST:8080",
		"http://127.0.0.1",
	} {
		if !b.OriginAllowed(origin) {
			t.Errorf("origin %q should be allowed", origin)
		}
	}
	for _, origin := range []string{
		"http://127.0.0.1:39200.evil.com",
		"http://127.0.0.1.evil.com",
		"http://127.0.0.1:39200/",
		"http://127.0.0.1:39200/path",
		"https://127.0.0.1:39200",
		"http://user@127.0.0.1:39200",
		"http://localhost.evil.com:39200",
		"http://127.0.0.1:39200?x=1",
		"null",
		"",
	} {
		if b.OriginAllowed(origin) {
			t.Errorf("origin %q must be rejected", origin)
		}
	}
	// Exact origin patterns only accept that exact port.
	exact := NewBridge(BridgeOptions{AllowedOrigins: []string{"https://app.example.com:8443"}})
	if !exact.OriginAllowed("https://app.example.com:8443") {
		t.Fatal("exact origin should match")
	}
	if exact.OriginAllowed("https://app.example.com:8444") || exact.OriginAllowed("https://app.example.com") {
		t.Fatal("exact origin pattern must not accept other ports")
	}
}

func TestCheckTokenEmptyTokenFailsClosed(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/system/reminders", nil)
	if CheckToken(req, "") {
		t.Fatal("empty configured token must refuse non-GET requests")
	}
	getReq := httptest.NewRequest(http.MethodGet, "/api/system/capabilities", nil)
	if !CheckToken(getReq, "") {
		t.Fatal("GET must stay readable without a token")
	}
}
