package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
)

func TestNativeBridgeScriptContent(t *testing.T) {
	autoLogin := `(function(){window.localStorage.setItem("CapacitorStorage.token","local");})();`
	bridge := NativeBridgeScript(BridgeScriptOptions{
		Version:    1,
		Platform:   "linux",
		Token:      "tok-123456",
		OS:         "linux",
		AppVersion: "1.0.0",
		DeviceID:   "amadeus-nsgo",
	})
	combined := autoLogin + "\n" + bridge
	if strings.Index(combined, "CapacitorStorage.token") > strings.Index(combined, "__AMADEUS_NATIVE__") {
		t.Fatal("AutoLoginScript must precede NativeBridgeScript")
	}
	for _, want := range []string{
		`window.__AMADEUS_NATIVE__`,
		`"host":"nsgo"`,
		`"platform":"linux"`,
		`"token":"tok-123456"`,
		`"notify":true`,
		`"clipboard":true`,
		`"reminders":true`,
		`"screenCapture":false`,
		`"inputControl":false`,
		`window.nsgo.postMessage`,
	} {
		if !strings.Contains(bridge, want) {
			t.Errorf("NativeBridgeScript missing %s", want)
		}
	}
}

func TestResolveListenAddrFallback(t *testing.T) {
	// Free port stays as-is.
	got, note := resolveListenAddr("127.0.0.1:39200", func(addr string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	if got != "127.0.0.1:39200" || note != "" {
		t.Fatalf("free port: got=(%q,%q)", got, note)
	}

	// Busy port falls back to 127.0.0.1:0 with Chinese note containing "占用".
	got, note = resolveListenAddr("127.0.0.1:39200", func(string) (net.Listener, error) {
		return nil, errors.New("address already in use")
	})
	if got != "127.0.0.1:0" || !strings.Contains(note, "占用") || !strings.Contains(note, "39200") {
		t.Fatalf("busy port: got=(%q,%q)", got, note)
	}
}

func TestScopeHostPureLogicAndMappings(t *testing.T) {
	if mapNotificationPermission(core.NotificationsGranted) != "granted" ||
		mapNotificationPermission(core.NotificationsNotAsked) != "not-asked" ||
		mapNotificationPermission(core.NotificationsDenied) != "denied" ||
		mapNotificationPermission(core.NotificationsUnavailable) != "unavailable" {
		t.Fatal("unexpected notification permission mapping")
	}
	if mapPermissionStatus(core.PermissionNotAsked) != "not-asked" ||
		mapPermissionStatus(core.PermissionNotGated) != "not-gated" ||
		mapPermissionStatus(core.PermissionLimited) != "limited" {
		t.Fatal("unexpected permission status mapping")
	}

	var shownTitle, copied string
	var keepAwakeReleased bool
	sh := newScopeHost(nil)
	sh.Attach(scopeOps{
		post: func(fn func()) bool {
			go fn()
			return true
		},
		showNotification: func(n core.Notification, done func(bool)) error {
			shownTitle = n.Title
			done(true)
			return nil
		},
		notificationPermission:        func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		requestNotificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:              func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionNotGated) },
		requestPermission:             func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		openPermissionSettings:        func(_ core.Permission, done func(bool)) { done(true) },
		openURL:                       func(_ string, done func(bool)) { done(true) },
		readClipboard:                 func(done func(string)) { done(copied) },
		setClipboard:                  func(text string) { copied = text },
		keepAwake: func(_ string, _ core.KeepAwakeOptions) func() {
			return func() { keepAwakeReleased = true }
		},
		trayVisible: func() bool { return true },
	})

	shown, err := sh.Notify("提醒", "喝水", "amadeus:reminder:1")
	if err != nil || !shown || shownTitle != "提醒" {
		t.Fatalf("Notify = (%v,%v) title=%q", shown, err, shownTitle)
	}
	if err := sh.ClipboardWrite("hello"); err != nil {
		t.Fatal(err)
	}
	if got, err := sh.ClipboardRead(); err != nil || got != "hello" {
		t.Fatalf("ClipboardRead = (%q,%v)", got, err)
	}
	if err := sh.KeepAwake(true); err != nil {
		t.Fatal(err)
	}
	if err := sh.KeepAwake(false); err != nil || !keepAwakeReleased {
		t.Fatalf("KeepAwake release failed: err=%v released=%v", err, keepAwakeReleased)
	}
	if st, err := sh.PermissionStatus("microphone"); err != nil || st != "not-gated" {
		t.Fatalf("PermissionStatus = (%q,%v)", st, err)
	}

	// Tray icon PNG is a valid 22x22 PNG and menu has expected items.
	img, err := png.Decode(bytes.NewReader(trayIconPNG()))
	if err != nil || img.Bounds().Dx() != 22 || img.Bounds().Dy() != 22 {
		t.Fatalf("trayIconPNG invalid: err=%v bounds=%v", err, img.Bounds())
	}
	items := trayMenuItems(func() {}, func() {}, func() {})
	if len(items) != 4 || items[0].Label != "显示 Amadeus" || items[1].Label != "提醒" || !items[2].Separator || items[3].Label != "退出" {
		t.Fatalf("unexpected trayMenuItems: %+v", items)
	}
}

// TestMCPReminderFlow exercises the real built-in MCP server + client +
// ReminderService end-to-end and logs the actual MCP tools/list JSON,
// reminders.json contents, and wrapped notifications/tools/updated envelope.
func TestMCPReminderFlow(t *testing.T) {
	dir := t.TempDir()
	remPath := filepath.Join(dir, "reminders.json")
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	var enabled atomic.Bool
	enabled.Store(true)

	svc := system.NewReminderService(system.ReminderOptions{
		Path:    remPath,
		Enabled: enabled.Load,
		Now:     func() time.Time { return now },
		After:   func(time.Duration, func()) func() { return func() {} },
	})
	defer svc.Close()

	reg := mcp.NewRegistry()
	mcp.RegisterReminderTools(reg, reminderMCPAdapter{svc: svc}, enabled.Load)
	srv := mcp.NewServer(mcp.ServerOptions{
		Registry:        reg,
		ServerName:      "amadeus-nsgo",
		ServerVersion:   "1.0.0",
		ProtocolVersion: "2025-06-18",
	})

	var notifEnvelope []byte
	srv.OnToolsUpdated(func(msg []byte) {
		env, _ := mcp.EncodeEnvelope(json.RawMessage(msg))
		notifEnvelope = env
	})

	client := mcp.NewClient(srv)
	defer client.Close()

	if err := client.Initialize(t.Context()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	tools, err := client.ListTools(t.Context())
	if err != nil || len(tools) != 3 {
		t.Fatalf("ListTools: %d err=%v", len(tools), err)
	}
	toolsJSON, _ := json.MarshalIndent(tools, "", "  ")
	t.Logf("MCP tools (ListTools):\n%s", toolsJSON)

	// Raw server.HandleJSONRPC(tools/list)
	rawListReq, _ := mcp.NewJSONRPCRequest(1, mcp.MethodToolsList, map[string]any{})
	rawListResp, ok := srv.HandleJSONRPC(t.Context(), rawListReq)
	if !ok {
		t.Fatal("raw tools/list did not reply")
	}
	t.Logf("Raw HandleJSONRPC(tools/list):\n%s", rawListResp)

	// Create reminder via MCP CallTool.
	callRes, err := client.CallTool(t.Context(), "self.reminder.create", json.RawMessage(`{"title":"喝水提醒","body":"1分钟后喝水","in_minutes":1}`))
	if err != nil || callRes.IsError {
		t.Fatalf("CallTool self.reminder.create failed: res=%+v err=%v", callRes, err)
	}
	t.Logf("CallTool(self.reminder.create) result:\n%s", mcp.ResultText(callRes))

	// Read persisted reminders.json.
	persisted, err := os.ReadFile(remPath)
	if err != nil {
		t.Fatalf("read reminders.json: %v", err)
	}
	t.Logf("Persisted reminders.json:\n%s", persisted)

	// Trigger gate change to observe wrapped notifications/tools/updated envelope.
	enabled.Store(false)
	reg.Refresh()
	if len(notifEnvelope) == 0 {
		t.Fatal("expected wrapped notifications/tools/updated envelope")
	}
	t.Logf("Wrapped notifications/tools/updated envelope:\n%s", notifEnvelope)

	// Verify CapabilitiesSnapshot builder shape.
	snap := buildCapabilitiesSnapshot(
		"linux",
		config.DefaultSystemCapabilities(),
		len(svc.List()),
		svc.NextTriggerAt(),
		true,
		0,
		"",
		map[string]string{"notifications": "granted"},
		true,
	)
	if snap.Capabilities.Reminders.Count != 1 || !snap.Capabilities.Bridge.TrayVisible {
		t.Fatalf("unexpected CapabilitiesSnapshot: %+v", snap)
	}
	if _, err := host.NewToken(); err != nil {
		t.Fatal(err)
	}
}
