package appserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

func systemTestStarter(context.Context, SessionRequest, transport.ServerTransport) (Session, error) {
	return nil, errors.New("unused in system tests")
}

type fakeSystemHost struct {
	mu              sync.Mutex
	caps            config.SystemCapabilities
	svc             *system.ReminderService
	screenSupported bool
	screenReason    string
	screenModes     []string
	captureFn       func(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error)
}

func newFakeSystemHost(t *testing.T, reminderPath string) *fakeSystemHost {
	t.Helper()
	f := &fakeSystemHost{
		caps:         config.DefaultSystemCapabilities(),
		screenReason: "当前 Linux 会话不支持屏幕捕获（需要 xdg-desktop-portal ScreenCast 与 PipeWire/GStreamer）",
	}
	f.svc = system.NewReminderService(system.ReminderOptions{
		Path: reminderPath,
		Enabled: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.caps.Reminders.Enabled
		},
		Sound: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.caps.Reminders.Sound
		},
		Now: func() time.Time { return time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC) },
	})
	_ = f.svc.Load()
	t.Cleanup(f.svc.Close)
	return f
}

func (f *fakeSystemHost) Capabilities() host.CapabilitiesSnapshot {
	f.mu.Lock()
	sc := f.caps
	screenSupported := f.screenSupported
	screenReason := f.screenReason
	screenModes := append([]string(nil), f.screenModes...)
	f.mu.Unlock()
	if screenModes == nil {
		screenModes = []string{}
	}
	list := f.svc.List()
	return host.CapabilitiesSnapshot{
		Version:  1,
		Platform: "linux",
		Capabilities: host.CapabilitiesMap{
			ScreenCapture: host.ScreenCaptureCap{
				Supported:           screenSupported,
				Enabled:             sc.ScreenCapture.Enabled,
				Permission:          "not-gated",
				Modes:               screenModes,
				FPS:                 sc.ScreenCapture.FPS,
				MaxWidth:            sc.ScreenCapture.MaxWidth,
				JPEGQuality:         sc.ScreenCapture.JPEGQuality,
				AutoIncludeInVision: sc.ScreenCapture.AutoIncludeInVision,
				Mode:                sc.ScreenCapture.Mode,
				Reason:              screenReason,
			},
			InputControl: host.InputControlCap{
				Supported:           false,
				Enabled:             sc.InputControl.Enabled,
				Permission:          "unavailable",
				Hotkey:              sc.InputControl.Hotkey,
				HotkeyState:         "unsupported",
				Reason:              "P3-P2 未交付",
				MaxActionsPerMinute: sc.InputControl.MaxActionsPerMinute,
				Scope:               sc.InputControl.Scope,
				ConfirmDangerous:    sc.InputControl.ConfirmDangerous,
			},
			Reminders: host.RemindersCap{
				Supported:  true,
				Enabled:    sc.Reminders.Enabled,
				Sound:      sc.Reminders.Sound,
				Count:      len(list),
				NextAt:     f.svc.NextTriggerAt(),
				Permission: "granted",
			},
			Notification: host.NotificationCap{Permission: "granted"},
			MCP: host.MCPCap{
				Enabled:         sc.MCP.Enabled,
				Initialized:     true,
				Tools:           3,
				ServerName:      sc.MCP.ServerName,
				ServerVersion:   sc.MCP.ServerVersion,
				ProtocolVersion: sc.MCP.ProtocolVersion,
			},
			Bridge: host.BridgeCap{Version: 1, Ops: host.SupportedBridgeOps()},
		},
		Permissions: map[string]string{"notifications": "granted"},
	}
}

func (f *fakeSystemHost) UpdateCapabilities(patch map[string]any) (host.CapabilitiesSnapshot, error) {
	f.mu.Lock()
	next, err := ApplyCapabilitiesPatch(f.caps, patch)
	if err != nil {
		f.mu.Unlock()
		return host.CapabilitiesSnapshot{}, err
	}
	f.caps = next
	f.mu.Unlock()
	return f.Capabilities(), nil
}

func (f *fakeSystemHost) ListReminders() []system.Reminder { return f.svc.List() }
func (f *fakeSystemHost) CreateReminder(in system.CreateInput) (system.Reminder, error) {
	return f.svc.Create(in)
}
func (f *fakeSystemHost) UpdateReminder(id string, patch system.ReminderPatch) (system.Reminder, error) {
	return f.svc.Update(id, patch)
}
func (f *fakeSystemHost) DeleteReminder(id string) error { return f.svc.Delete(id) }
func (f *fakeSystemHost) RequestPermission(name string) (string, error) {
	return "granted", nil
}
func (f *fakeSystemHost) CaptureScreen(ctx context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
	f.mu.Lock()
	fn := f.captureFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return host.ScreenCaptureResult{}, &host.ScreenCaptureError{
		Code:    host.ScreenCaptureErrUnsupported,
		Message: "fake screen capture not configured",
	}
}

func TestSystemUnavailableWhenNil(t *testing.T) {
	h, err := NewHandler(Options{SessionStarter: systemTestStarter})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/system/capabilities", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":503`) {
		t.Fatalf("nil SystemHost = %d %s", rec.Code, rec.Body.String())
	}
}

func TestSystemCapabilitiesRemindersAndToken(t *testing.T) {
	remPath := filepath.Join(t.TempDir(), "reminders.json")
	fsh := newFakeSystemHost(t, remPath)
	const token = "secret-test-token"

	h, err := NewHandler(Options{
		SessionStarter: systemTestStarter,
		SystemHost:     fsh,
		SystemToken:    token,
	})
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body string, withToken bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if withToken {
			req.Header.Set("X-Amadeus-Token", token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// GET capabilities without token succeeds and carries no-store.
	rec := do(http.MethodGet, "/api/system/capabilities", "", false)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET capabilities = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"reminders"`) || !strings.Contains(rec.Body.String(), `"mcp"`) {
		t.Fatalf("unexpected capabilities body: %s", rec.Body.String())
	}

	// PUT capabilities without token -> 401.
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"reminders":{"enabled":false}}`, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT without token = %d, want 401", rec.Code)
	}

	// PUT capabilities with invalid field -> 400.
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"reminders":{"bogus":1}}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT bogus field = %d, want 400", rec.Code)
	}

	// Disable reminders -> POST reminder returns 403.
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"reminders":{"enabled":false}}`, true); rec.Code != http.StatusOK {
		t.Fatalf("PUT disable reminders = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/system/reminders", `{"body":"喝水","in_minutes":5}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("POST reminder while disabled = %d, want 403", rec.Code)
	}

	// Re-enable reminders -> POST reminder succeeds.
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"reminders":{"enabled":true}}`, true); rec.Code != http.StatusOK {
		t.Fatalf("PUT enable reminders = %d", rec.Code)
	}
	rec = do(http.MethodPost, "/api/system/reminders", `{"title":"喝水","body":"记得喝水","in_minutes":10}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST reminder = %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Code int             `json:"code"`
		Data system.Reminder `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Code != 0 || created.Data.ID == "" || created.Data.Body != "记得喝水" {
		t.Fatalf("unexpected created response: %+v", created)
	}

	// GET reminders returns item and total=1.
	rec = do(http.MethodGet, "/api/system/reminders", "", false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), created.Data.ID) || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("GET reminders = %d %s", rec.Code, rec.Body.String())
	}

	// Restart (new Handler + new fakeSystemHost sharing remPath) still sees persisted reminder.
	fsh2 := newFakeSystemHost(t, remPath)
	h2, err := NewHandler(Options{SessionStarter: systemTestStarter, SystemHost: fsh2, SystemToken: token})
	if err != nil {
		t.Fatal(err)
	}
	recRestart := httptest.NewRecorder()
	h2.ServeHTTP(recRestart, httptest.NewRequest(http.MethodGet, "/api/system/reminders", nil))
	if recRestart.Code != http.StatusOK || !strings.Contains(recRestart.Body.String(), created.Data.ID) {
		t.Fatalf("after restart GET reminders = %d %s", recRestart.Code, recRestart.Body.String())
	}

	// PATCH disables reminder.
	rec = do(http.MethodPatch, "/api/system/reminders/"+created.Data.ID, `{"enabled":false}`, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("PATCH reminder = %d %s", rec.Code, rec.Body.String())
	}

	// Unknown ID -> 404.
	if rec := do(http.MethodPatch, "/api/system/reminders/r-missing", `{"enabled":true}`, true); rec.Code != http.StatusNotFound {
		t.Fatalf("PATCH missing = %d, want 404", rec.Code)
	}

	// DELETE removes reminder.
	if rec := do(http.MethodDelete, "/api/system/reminders/"+created.Data.ID, "", true); rec.Code != http.StatusOK {
		t.Fatalf("DELETE reminder = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodGet, "/api/system/reminders", "", false)
	if !strings.Contains(rec.Body.String(), `"items":[]`) || !strings.Contains(rec.Body.String(), `"total":0`) {
		t.Fatalf("after DELETE GET reminders = %s", rec.Body.String())
	}

	// Permission request valid vs invalid.
	if rec := do(http.MethodPost, "/api/system/permission/request", `{"name":"notifications"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("POST permission/request = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/system/permission/request", `{"name":"invalid"}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST invalid permission = %d, want 400", rec.Code)
	}

	// E4 screen routes require token on POST and reject when disabled; P3-P2 control routes remain 404.
	if rec := do(http.MethodPost, "/api/system/screen/capture", `{}`, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("screen/capture without token = %d, want 401", rec.Code)
	}
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"screenCapture":{"enabled":false}}`, true); rec.Code != http.StatusOK {
		t.Fatalf("explicitly disable screen capture = %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/system/screen/capture", `{}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("screen/capture while disabled = %d, want 403", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/system/screen/status", "", false); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":false`) {
		t.Fatalf("screen/status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/system/control/start", `{}`, true); rec.Code != http.StatusNotFound {
		t.Fatalf("control/start = %d, want 404", rec.Code)
	}
}

func TestInputControlCannotBeEnabledInP3P0(t *testing.T) {
	remPath := filepath.Join(t.TempDir(), "reminders.json")
	fsh := newFakeSystemHost(t, remPath)
	h, err := NewHandler(Options{SessionStarter: systemTestStarter, SystemHost: fsh, SystemToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/system/capabilities", bytes.NewBufferString(`{"inputControl":{"enabled":true}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Amadeus-Token", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "inputControl.enabled") {
		t.Fatalf("inputControl.enabled=true must be rejected: %d %s", rec.Code, rec.Body.String())
	}
	// The stored config must still have it off.
	fsh.mu.Lock()
	enabled := fsh.caps.InputControl.Enabled
	fsh.mu.Unlock()
	if enabled {
		t.Fatal("inputControl.enabled must remain false")
	}
	// Turning it off (a no-op) is accepted.
	req = httptest.NewRequest(http.MethodPut, "/api/system/capabilities", bytes.NewBufferString(`{"inputControl":{"enabled":false}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Amadeus-Token", "tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inputControl.enabled=false = %d %s", rec.Code, rec.Body.String())
	}
}

func TestFunCapabilitiesPatchValidation(t *testing.T) {
	cur := config.DefaultSystemCapabilities()

	next, err := ApplyCapabilitiesPatch(cur, map[string]any{
		"fun": map[string]any{
			"petBubbles": map[string]any{
				"enabled":            false,
				"quietHours":         "23:30-06:30",
				"maxPerDay":          4,
				"intervalMinMinutes": 90,
				"intervalMaxMinutes": 180,
			},
			"notifyVoice": map[string]any{
				"enabled": false,
			},
		},
	})
	if err != nil {
		t.Fatalf("valid fun patch failed: %v", err)
	}
	if next.Fun.PetBubbles.Enabled || next.Fun.PetBubbles.QuietHours != "23:30-06:30" ||
		next.Fun.PetBubbles.MaxPerDay != 4 || next.Fun.PetBubbles.IntervalMinMinutes != 90 ||
		next.Fun.PetBubbles.IntervalMaxMinutes != 180 || next.Fun.NotifyVoice.Enabled {
		t.Fatalf("unexpected patched fun config: %+v", next.Fun)
	}

	// Phase 2 fun switches: petGestures (2-3), callMe (2-1), screenAware (2-2), petTouch (E2).
	p2, err := ApplyCapabilitiesPatch(cur, map[string]any{
		"fun": map[string]any{
			"petGestures": map[string]any{"enabled": false},
			"callMe": map[string]any{
				"enabled":     true,
				"wakingHours": "09:30-22:00",
				"maxPerDay":   2,
				"minGapHours": 8,
			},
			"screenAware": map[string]any{"enabled": true},
			"petTouch":    map[string]any{"enabled": true},
			"videoWatch": map[string]any{
				"enabled":    false,
				"thresholds": []any{3, 10, 20},
				"packages":   []any{"com.ss.android.ugc.aweme", "tv.danmaku.bili"},
			},
		},
	})
	if err != nil {
		t.Fatalf("valid phase-2 fun patch failed: %v", err)
	}
	if p2.Fun.PetGestures.Enabled || !p2.Fun.CallMe.Enabled || p2.Fun.CallMe.WakingHours != "09:30-22:00" ||
		p2.Fun.CallMe.MaxPerDay != 2 || p2.Fun.CallMe.MinGapHours != 8 || !p2.Fun.ScreenAware.Enabled ||
		!p2.Fun.PetTouch.Enabled || p2.Fun.VideoWatch.Enabled || len(p2.Fun.VideoWatch.Thresholds) != 3 ||
		p2.Fun.VideoWatch.Thresholds[0] != 3 || len(p2.Fun.VideoWatch.Packages) != 2 {
		t.Fatalf("unexpected phase-2 fun patch: %+v", p2.Fun)
	}
	// Defaults: petGestures on, callMe off (10:00-21:00, 1/day, 6h gap), screenAware off, petTouch off.
	def := config.DefaultSystemCapabilities()
	if !def.Fun.PetGestures.Enabled || def.Fun.CallMe.Enabled || def.Fun.CallMe.WakingHours != "10:00-21:00" ||
		def.Fun.CallMe.MaxPerDay != 1 || def.Fun.CallMe.MinGapHours != 6 || def.Fun.ScreenAware.Enabled ||
		def.Fun.PetTouch.Enabled {
		t.Fatalf("unexpected phase-2 fun defaults: %+v", def.Fun)
	}

	for name, patch := range map[string]map[string]any{
		"bad quietHours":      {"fun": map[string]any{"petBubbles": map[string]any{"quietHours": "25:00-07:00"}}},
		"zero maxPerDay":      {"fun": map[string]any{"petBubbles": map[string]any{"maxPerDay": 0}}},
		"max less than min":   {"fun": map[string]any{"petBubbles": map[string]any{"intervalMinMinutes": 200, "intervalMaxMinutes": 100}}},
		"unknown fun key":     {"fun": map[string]any{"other": map[string]any{}}},
		"unknown bubble":      {"fun": map[string]any{"petBubbles": map[string]any{"bubbles": []string{"x"}}}},
		"bad notifyVoice":     {"fun": map[string]any{"notifyVoice": map[string]any{"enabled": "yes"}}},
		"bad petGestures":     {"fun": map[string]any{"petGestures": map[string]any{"enabled": "on"}}},
		"unknown petGesture":  {"fun": map[string]any{"petGestures": map[string]any{"longPress": true}}},
		"bad callMe enabled":  {"fun": map[string]any{"callMe": map[string]any{"enabled": 1}}},
		"bad wakingHours":     {"fun": map[string]any{"callMe": map[string]any{"wakingHours": "10:00"}}},
		"empty wakingHours":   {"fun": map[string]any{"callMe": map[string]any{"wakingHours": "10:00-10:00"}}},
		"callMe maxPerDay 0":  {"fun": map[string]any{"callMe": map[string]any{"maxPerDay": 0}}},
		"callMe maxPerDay 11": {"fun": map[string]any{"callMe": map[string]any{"maxPerDay": 11}}},
		"callMe gap 0":        {"fun": map[string]any{"callMe": map[string]any{"minGapHours": 0}}},
		"callMe gap 25":       {"fun": map[string]any{"callMe": map[string]any{"minGapHours": 25}}},
		"unknown callMe":      {"fun": map[string]any{"callMe": map[string]any{"quietHours": "00:00-07:00"}}},
		"bad screenAware":     {"fun": map[string]any{"screenAware": map[string]any{"enabled": "yes"}}},
		"unknown screenAware": {"fun": map[string]any{"screenAware": map[string]any{"screenshots": true}}},
		"bad petTouch":        {"fun": map[string]any{"petTouch": map[string]any{"enabled": "yes"}}},
		"unknown petTouch":    {"fun": map[string]any{"petTouch": map[string]any{"fps": 30}}},
		"bad vw enabled":      {"fun": map[string]any{"videoWatch": map[string]any{"enabled": "yes"}}},
		"empty vw thresholds": {"fun": map[string]any{"videoWatch": map[string]any{"thresholds": []any{}}}},
		"bad vw threshold":    {"fun": map[string]any{"videoWatch": map[string]any{"thresholds": []any{0}}}},
		"bad vw package":      {"fun": map[string]any{"videoWatch": map[string]any{"packages": []any{""}}}},
		"unknown vw field":    {"fun": map[string]any{"videoWatch": map[string]any{"screenshots": true}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ApplyCapabilitiesPatch(cur, patch); err == nil {
				t.Fatalf("expected validation error for %s", name)
			}
		})
	}
}

func TestSystemScreenRoutesAndCapabilityGating(t *testing.T) {
	remPath := filepath.Join(t.TempDir(), "reminders.json")
	fsh := newFakeSystemHost(t, remPath)
	const token = "screen-test-token"

	h, err := NewHandler(Options{
		SessionStarter: systemTestStarter,
		SystemHost:     fsh,
		SystemToken:    token,
	})
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body string, withToken bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if withToken {
			req.Header.Set("X-Amadeus-Token", token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Default status: supported=false, enabled on demand, carries reason & platform.
	rec := do(http.MethodGet, "/api/system/screen/status", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /screen/status = %d %s", rec.Code, rec.Body.String())
	}
	var statusResp struct {
		Code int                      `json:"code"`
		Data host.ScreenCaptureStatus `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if statusResp.Data.Supported || !statusResp.Data.Enabled || statusResp.Data.Reason == "" || statusResp.Data.Platform != "linux" {
		t.Fatalf("unexpected default screen status: %+v", statusResp.Data)
	}

	// 2. Enabling while supported=false is rejected with 400 + reason; disabling stays 200.
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"screenCapture":{"enabled":true}}`, true); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持") {
		t.Fatalf("enable while unsupported = %d %s, want 400 with reason", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"screenCapture":{"enabled":false}}`, true); rec.Code != http.StatusOK {
		t.Fatalf("disable while unsupported = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// 3. Mark platform supported, keep enabled=false -> capture returns 403.
	fsh.mu.Lock()
	fsh.screenSupported = true
	fsh.screenReason = ""
	fsh.screenModes = []string{"pick", "stream"}
	fsh.mu.Unlock()

	if rec := do(http.MethodPost, "/api/system/screen/capture", `{}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("capture while disabled = %d %s, want 403", rec.Code, rec.Body.String())
	}

	// 4. Enable via PUT /capabilities -> succeeds; inject fake capture -> POST /screen/capture returns 200.
	if rec := do(http.MethodPut, "/api/system/capabilities", `{"screenCapture":{"enabled":true}}`, true); rec.Code != http.StatusOK {
		t.Fatalf("enable while supported = %d %s", rec.Code, rec.Body.String())
	}

	var gotReq host.ScreenCaptureRequest
	fsh.mu.Lock()
	fsh.captureFn = func(_ context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
		gotReq = req
		return host.ScreenCaptureResult{
			OK:          true,
			ImageBase64: "/9j/4AAQ",
			MIME:        "image/jpeg",
			Width:       1280,
			Height:      720,
			Bytes:       4096,
			CapturedAt:  "2026-12-29T12:00:00Z",
			Display:     "main",
		}, nil
	}
	fsh.mu.Unlock()

	rec = do(http.MethodPost, "/api/system/screen/capture", `{"maxWidth":1024}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /screen/capture = %d %s", rec.Code, rec.Body.String())
	}
	var capResp struct {
		Code int                      `json:"code"`
		Data host.ScreenCaptureResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &capResp); err != nil {
		t.Fatal(err)
	}
	if !capResp.Data.OK || capResp.Data.ImageBase64 != "/9j/4AAQ" || capResp.Data.MIME != "image/jpeg" || capResp.Data.Width != 1280 || capResp.Data.Height != 720 || capResp.Data.Bytes != 4096 || capResp.Data.CapturedAt == "" {
		t.Fatalf("unexpected capture payload: %+v", capResp.Data)
	}
	if gotReq.MaxWidth != 1024 || gotReq.JPEGQuality != 70 {
		t.Fatalf("unexpected forwarded request: %+v", gotReq)
	}

	// 5. Invalid maxWidth rejected with 400.
	if rec := do(http.MethodPost, "/api/system/screen/capture", `{"maxWidth":80}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid maxWidth = %d, want 400", rec.Code)
	}

	// 6. Error code mapping: denied -> 403, cancelled -> 400, timeout -> 504, unsupported -> 501.
	for _, tc := range []struct {
		code   string
		status int
	}{
		{host.ScreenCaptureErrDenied, http.StatusForbidden},
		{host.ScreenCaptureErrBlockedSensitive, http.StatusForbidden},
		{host.ScreenCaptureErrBlackScreen, http.StatusUnprocessableEntity},
		{host.ScreenCaptureErrCancelled, http.StatusBadRequest},
		{host.ScreenCaptureErrTimeout, http.StatusGatewayTimeout},
		{host.ScreenCaptureErrUnsupported, http.StatusNotImplemented},
	} {
		fsh.mu.Lock()
		fsh.captureFn = func(context.Context, host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			return host.ScreenCaptureResult{}, &host.ScreenCaptureError{Code: tc.code, Message: "err-" + tc.code}
		}
		fsh.mu.Unlock()
		rec := do(http.MethodPost, "/api/system/screen/capture", `{}`, true)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), "err-"+tc.code) {
			t.Fatalf("error %s -> %d %s, want %d", tc.code, rec.Code, rec.Body.String(), tc.status)
		}
	}
}
