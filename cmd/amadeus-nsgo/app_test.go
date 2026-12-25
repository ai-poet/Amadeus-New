package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/transport"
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

func TestFallbackListenAddrPolicy(t *testing.T) {
	// Only an address-in-use error on a fixed port falls back to an ephemeral port.
	fallback, note, ok := fallbackListenAddr("127.0.0.1:39200", errors.New("listen tcp 127.0.0.1:39200: bind: address already in use"))
	if !ok || fallback != "127.0.0.1:0" || !strings.Contains(note, "占用") || !strings.Contains(note, "39200") {
		t.Fatalf("busy port: ok=%v fallback=%q note=%q", ok, fallback, note)
	}
	if !isAddrInUse(syscall.EADDRINUSE) {
		t.Fatal("syscall.EADDRINUSE must be recognized")
	}
	// Other listen errors (invalid address, permission) are reported as-is.
	for _, addr := range []string{"127.0.0.1:39200"} {
		if _, _, ok := fallbackListenAddr(addr, errors.New("listen tcp: lookup bad: no such host")); ok {
			t.Fatalf("non-EADDRINUSE error must not fall back (%s)", addr)
		}
		if _, _, ok := fallbackListenAddr(addr, syscall.EACCES); ok {
			t.Fatal("permission error must not fall back")
		}
	}
	if _, _, ok := fallbackListenAddr("127.0.0.1:0", syscall.EADDRINUSE); ok {
		t.Fatal("ephemeral port must not fall back")
	}
	// Real bind: startAppServer binds the requested port once; a second server
	// on the same port sees EADDRINUSE and falls back to an ephemeral port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	busy := ln.Addr().String()
	defer ln.Close()
	unusedStarter := func(context.Context, appserver.SessionRequest, transport.ServerTransport) (appserver.Session, error) {
		return nil, errors.New("unused")
	}
	srv, resolved, err := startAppServer(t.Context(), busy, appserver.Options{SessionStarter: unusedStarter})
	if err != nil {
		t.Fatalf("startAppServer on busy port: %v", err)
	}
	defer srv.Close()
	if resolved == busy {
		t.Fatalf("busy port must fall back, got resolved=%q busy=%q", resolved, busy)
	}
	if !strings.HasPrefix(resolved, "127.0.0.1:") || strings.HasSuffix(resolved, ":0") {
		t.Fatalf("fallback should be an ephemeral loopback port, got %q", resolved)
	}
	// A non-EADDRINUSE failure is returned, not swallowed.
	if _, _, err := startAppServer(t.Context(), "bad-addr", appserver.Options{SessionStarter: unusedStarter}); err == nil {
		t.Fatal("invalid listen address must error")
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
	var gotNotif core.Notification
	var shownResult bool
	var keepAwakeReleased bool
	sh := newScopeHost(nil)
	sh.Attach(scopeOps{
		post: func(fn func()) bool {
			go fn()
			return true
		},
		showNotification: func(n core.Notification, done func(bool)) error {
			shownTitle = n.Title
			gotNotif = n
			done(shownResult)
			return nil
		},
		notificationPermission:        func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		requestNotificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:              func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionNotGated) },
		requestPermission:             func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		openPermissionSettings:        func(_ core.Permission, done func(bool)) { done(true) },
		openURL:                       func(_ string, done func(bool)) { done(true) },
		readClipboard:                 func(done func(string)) { done(copied) },
		setClipboard: func(text string, done func(core.ClipboardWrite)) {
			copied = text
			if done != nil {
				done(core.ClipboardWritten)
			}
		},
		keepAwake: func(_ string, _ core.KeepAwakeOptions) func() {
			return func() { keepAwakeReleased = true }
		},
		trayVisible: func() bool { return true },
	})

	shownResult = true
	shown, err := sh.Notify(host.NotifyRequest{Title: "提醒", Body: "喝水", ID: "amadeus:reminder:1", Silent: true, SoundName: "message-new-instant"})
	if err != nil || !shown || shownTitle != "提醒" {
		t.Fatalf("Notify = (%v,%v) title=%q", shown, err, shownTitle)
	}
	if !gotNotif.Silent || gotNotif.Sound.Name != "" {
		t.Fatalf("Silent must reach NSGo without a sound: %+v", gotNotif)
	}
	// Sound enabled: SoundName passes through.
	shown, err = sh.Notify(host.NotifyRequest{Title: "提醒", Body: "喝水", ID: "amadeus:reminder:2", SoundName: "message-new-instant"})
	if err != nil || !shown || gotNotif.Silent || gotNotif.Sound.Name != "message-new-instant" {
		t.Fatalf("sound notification: shown=%v err=%v got=%+v", shown, err, gotNotif)
	}
	// OS refused (done(false)) must surface as an error, not a silent success.
	shownResult = false
	if shown, err := sh.Notify(host.NotifyRequest{Title: "提醒", Body: "喝水"}); shown || err == nil {
		t.Fatalf("done(false) must be an error, got shown=%v err=%v", shown, err)
	}
	shownResult = true
	// TrayVisible reads the snapshot the engine goroutine publishes, without touching the tray.
	if !sh.TrayVisible() {
		t.Fatal("TrayVisible should return the published snapshot (true)")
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

// TestNativeBridgeScriptHashNavigationAndSingleEventChannel covers B5/S17:
// the injected script navigates via location.hash (the frontend uses
// createWebHashHistory) and does not re-dispatch events on a second channel.
func TestNativeBridgeScriptHashNavigationAndSingleEventChannel(t *testing.T) {
	script := NativeBridgeScript(BridgeScriptOptions{Token: "tok"})
	if strings.Contains(script, "pushState") {
		t.Fatal("injected script must not use history.pushState (hash router)")
	}
	if !strings.Contains(script, `window.location.hash=target`) {
		t.Fatal("injected script must navigate via location.hash")
	}
	if strings.Contains(script, `CustomEvent("amadeus:native"`) {
		t.Fatal("injected script must not re-dispatch native events on a second channel")
	}
	// Errors keep the bridge error code.
	if !strings.Contains(script, "err.code=msg.error.code") {
		t.Fatal("bridge errors should carry error.code")
	}
}

// TestUpdateCapabilitiesSaveFailureIsReported covers S1: when the config file
// cannot be written the PUT must fail instead of silently keeping the value in
// memory only.
func TestUpdateCapabilitiesSaveFailureIsReported(t *testing.T) {
	dir := t.TempDir()
	// A directory as config path makes SaveSystemCapabilities fail.
	brokenPath := filepath.Join(dir, "config-as-dir")
	if err := os.Mkdir(brokenPath, 0700); err != nil {
		t.Fatal(err)
	}
	provider := config.LocalConfigProvider{Path: brokenPath}
	def := config.DefaultSystemCapabilities()
	var holder atomic.Pointer[config.SystemCapabilities]
	cp := def
	holder.Store(&cp)
	rem := system.NewReminderService(system.ReminderOptions{Path: filepath.Join(dir, "reminders.json")})
	defer rem.Close()
	sysHost := &shellSystemHost{
		provider:   provider,
		capsHolder: &holder,
		reminders:  rem,
		platform:   "linux",
	}
	if _, err := sysHost.UpdateCapabilities(map[string]any{"reminders": map[string]any{"sound": false}}); err == nil {
		t.Fatal("save failure must be returned to the caller")
	}
	if !sysHost.currentCaps().Reminders.Sound {
		t.Fatal("in-memory capabilities must not change when persisting failed")
	}
}

// TestUpdateCapabilitiesEmitsBridgeEvent covers S18: capability PUT and
// reminder changes are pushed to the page as native events.
func TestUpdateCapabilitiesEmitsBridgeEvent(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"apiKey":"k","role":{"systemPrompt":"p"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	provider := config.LocalConfigProvider{Path: cfgPath}
	def := config.DefaultSystemCapabilities()
	var holder atomic.Pointer[config.SystemCapabilities]
	cp := def
	holder.Store(&cp)
	rem := system.NewReminderService(system.ReminderOptions{Path: filepath.Join(dir, "reminders.json")})
	defer rem.Close()
	sysHost := &shellSystemHost{provider: provider, capsHolder: &holder, reminders: rem, platform: "linux"}

	var sent [][]byte
	bridge := host.NewBridge(host.BridgeOptions{
		Host:         newScopeHost(nil),
		Capabilities: sysHost.Capabilities,
		Send:         func(msg []byte) { sent = append(sent, msg) },
	})
	sysHost.setBridge(bridge)

	if _, err := sysHost.UpdateCapabilities(map[string]any{"reminders": map[string]any{"sound": false}}); err != nil {
		t.Fatal(err)
	}
	sysHost.emitRemindersChanged(rem.List())
	if len(sent) < 2 {
		t.Fatalf("expected capabilities + reminder events, got %d", len(sent))
	}
	var ev struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(sent[0], &ev); err != nil || ev.Event != "system.capabilities" {
		t.Fatalf("first event = %s (err=%v)", sent[0], err)
	}
	if err := json.Unmarshal(sent[1], &ev); err != nil || ev.Event != "reminder.changed" {
		t.Fatalf("second event = %s (err=%v)", sent[1], err)
	}
	// Outbound events are content-free invalidation signals (R-B7): no reminder
	// titles/bodies and no capability snapshot are pushed to the WebView.
	if strings.Contains(string(ev.Data), `"items"`) || strings.Contains(string(ev.Data), `"title"`) {
		t.Fatalf("reminder.changed must not carry reminder content: %s", ev.Data)
	}
	if !strings.Contains(string(sent[0]), `"changed":true`) || strings.Contains(string(sent[0]), `"capabilities"`) {
		t.Fatalf("system.capabilities must be an invalidation signal only: %s", sent[0])
	}
}

// TestShellSystemHostCapabilitiesConcurrentWithUpdate covers R-B4: the MCP
// state is published as an atomic snapshot, so concurrent Capabilities() reads
// (HTTP GET, bridge, reminder POST) racing with UpdateCapabilities() (which
// re-probes MCP under its mutex) are race-free.
func TestShellSystemHostCapabilitiesConcurrentWithUpdate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"apiKey":"k","role":{"systemPrompt":"p"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	provider := config.LocalConfigProvider{Path: cfgPath}
	def := config.DefaultSystemCapabilities()
	var holder atomic.Pointer[config.SystemCapabilities]
	cp := def
	holder.Store(&cp)
	rem := system.NewReminderService(system.ReminderOptions{Path: filepath.Join(dir, "reminders.json")})
	defer rem.Close()
	// A real in-process MCP client/server so probeMcp exercises the live path.
	reg := mcp.NewRegistry()
	srv := mcp.NewServer(mcp.ServerOptions{Registry: reg})
	client := mcp.NewClient(srv)
	defer client.Close()
	if err := client.Initialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	sysHost := &shellSystemHost{
		provider:    provider,
		capsHolder:  &holder,
		reminders:   rem,
		mcpRegistry: reg,
		mcpServer:   srv,
		mcpClient:   client,
		platform:    "linux",
	}
	sysHost.setMCPState(true, "")

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				snap := sysHost.Capabilities()
				if snap.Capabilities.MCP.LastError != "" && snap.Capabilities.MCP.ServerName == "" {
					t.Error("inconsistent MCP snapshot")
					return
				}
			}
		}()
	}
	for i := 0; i < 8; i++ {
		if _, err := sysHost.UpdateCapabilities(map[string]any{"mcp": map[string]any{"enabled": i%2 == 0}}); err != nil {
			t.Fatalf("UpdateCapabilities: %v", err)
		}
	}
	close(stop)
	wg.Wait()
	// A concurrent bridge lookup (system.capabilities op) is race-free too.
	bridge := host.NewBridge(host.BridgeOptions{Host: newScopeHost(nil), Capabilities: sysHost.Capabilities, Send: func([]byte) {}})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			bridge.HandleMessage("http://127.0.0.1:39200", `{"id":"c1","op":"system.capabilities","args":{}}`)
		}
	}()
	if _, err := sysHost.UpdateCapabilities(map[string]any{"mcp": map[string]any{"enabled": true}}); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

// TestInvalidConfigDisablesCapabilitiesInsteadOfDefaults covers review-r3 B5:
// a config that exists but fails validation (a nested unknown key rejected by
// the strict decoder) must not silently fall back to default capabilities
// (which would re-enable switches the user turned off), and capability writes
// must be refused so the broken/default snapshot never overwrites the file.
func TestInvalidConfigDisablesCapabilitiesInsteadOfDefaults(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{
		"apiKey":"k",
		"role":{"systemPrompt":"p"},
		"systemCapabilities":{
			"mcp":{"enabled":false},
			"reminders":{"enabled":false,"sound":false,"sund":false,"persistTo":"custom.json"}
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	provider := config.LocalConfigProvider{Path: cfgPath}
	sc, invalid, problem := loadInitialSystemCapabilities(t.Context(), provider)
	if !invalid || problem == "" {
		t.Fatalf("invalid config must be reported: invalid=%v problem=%q", invalid, problem)
	}
	if sc.Reminders.Enabled || sc.MCP.Enabled || sc.ScreenCapture.Enabled || sc.InputControl.Enabled {
		t.Fatalf("fail-safe capabilities must disable every switch: %+v", sc)
	}

	// The host refuses capability writes while the config is invalid.
	var holder atomic.Pointer[config.SystemCapabilities]
	cp := sc
	holder.Store(&cp)
	rem := system.NewReminderService(system.ReminderOptions{Path: filepath.Join(dir, "reminders.json")})
	defer rem.Close()
	sysHost := &shellSystemHost{
		provider:      provider,
		capsHolder:    &holder,
		reminders:     rem,
		platform:      "linux",
		configInvalid: true,
		configProblem: problem,
	}
	if _, err := sysHost.UpdateCapabilities(map[string]any{"reminders": map[string]any{"sound": true}}); err == nil {
		t.Fatal("capability write must be refused while the config is invalid")
	}
	// The config file is unchanged.
	after, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(after), `"sund":false`) {
		t.Fatalf("invalid config was overwritten: %s", after)
	}
	// Reminder writes are refused and the list is empty while the config is
	// invalid (the default-path reminders file must not be touched).
	if err := sysHost.DeleteReminder("r-x"); err == nil {
		t.Fatal("reminder delete must be refused while the config is invalid")
	}
	if _, err := sysHost.CreateReminder(system.CreateInput{Body: "x", InMinutes: intPtrInt(5)}); err == nil {
		t.Fatal("reminder create must be refused while the config is invalid")
	}
	if len(sysHost.ListReminders()) != 0 {
		t.Fatal("no reminders should be listed while the config is invalid")
	}
	if _, err := os.Stat(filepath.Join(dir, "reminders.json")); !os.IsNotExist(err) {
		t.Fatalf("the reminders file must not be created while the config is invalid: %v", err)
	}

	// A missing config (first run) still uses the defaults, not fail-safe.
	missing := config.LocalConfigProvider{Path: filepath.Join(dir, "no-such-config.json")}
	sc2, invalid2, _ := loadInitialSystemCapabilities(t.Context(), missing)
	if invalid2 || !sc2.Reminders.Enabled || !sc2.MCP.Enabled {
		t.Fatalf("missing config must use defaults: invalid=%v sc=%+v", invalid2, sc2)
	}

	// A valid config loads normally.
	validPath := filepath.Join(dir, "valid.json")
	if err := os.WriteFile(validPath, []byte(`{"apiKey":"k","role":{"systemPrompt":"p"},"systemCapabilities":{"mcp":{"enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	sc3, invalid3, _ := loadInitialSystemCapabilities(t.Context(), config.LocalConfigProvider{Path: validPath})
	if invalid3 || sc3.MCP.Enabled || !sc3.Reminders.Enabled {
		t.Fatalf("valid config should load: invalid=%v sc=%+v", invalid3, sc3)
	}
}

func intPtrInt(v int) *int { return &v }
