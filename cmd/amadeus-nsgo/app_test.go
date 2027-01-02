package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/host/system"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

func TestAudioCommandsKeepBridgeDeliveryOrder(t *testing.T) {
	if isAudioCommand(`{"op":"notify","args":{"body":"audioBg.activateCapture"}}`) {
		t.Fatal("unrelated bridge traffic must stay independent")
	}
	var commands audioCommandQueue
	start := make(chan struct{})
	calls := make(chan string, 5)
	ops := []string{"startBackground", "activateCapture", "deactivateCapture", "stopBackground", "getStatus"}
	for _, op := range ops {
		if !isAudioCommand(`{"id":"1","op":"audioBg.` + op + `","args":{}}`) {
			t.Fatalf("missing ordered command %q", op)
		}
		commands.enqueue(func() {
			if op == "activateCapture" {
				<-start
			}
			calls <- op
		})
	}
	close(start)
	for _, want := range ops {
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("audio command = %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("blocked waiting for %q", want)
		}
	}
}

func TestNativeBridgeScriptCapabilities(t *testing.T) {
	desktopJS := NativeBridgeScript(BridgeScriptOptions{
		Version:     1,
		Platform:    "macos",
		Token:       "tok123",
		OS:          "darwin",
		AppVersion:  "2.0.0-alpha-5",
		AppBuild:    "201",
		DeviceID:    "amadeus-nsgo",
		BackendMode: "cloud",
		AndroidHost: false,
	})
	for _, want := range []string{
		`"host":"nsgo"`,
		`"platform":"macos"`,
		`"filePicker":"bridge"`,
		`"camera":true`,
		`"location":true`,
		`"haptics":false`,
		`"androidHost":false`,
		`"backendMode":"cloud"`,
		`window.__AMADEUS_NATIVE__=meta;`,
	} {
		if !strings.Contains(desktopJS, want) {
			t.Errorf("desktop bridge script missing %s", want)
		}
	}

	androidJS := NativeBridgeScript(BridgeScriptOptions{
		Version:     1,
		Platform:    "android",
		Token:       "tok456",
		OS:          "android",
		AppVersion:  "2.0.0-alpha-5",
		AppBuild:    "201",
		BackendMode: "cloud",
		AndroidHost: true,
	})
	for _, want := range []string{
		`"platform":"android"`,
		`"haptics":true`,
		`"statusBar":true`,
		`"backButton":true`,
		`"apkUpdate":true`,
		`"androidHost":true`,
	} {
		if !strings.Contains(androidJS, want) {
			t.Errorf("android bridge script missing %s", want)
		}
	}
}

func TestFallbackListenAddr(t *testing.T) {
	if fb, note, ok := fallbackListenAddr("127.0.0.1:39200", syscall.EADDRINUSE); !ok || fb != "127.0.0.1:0" || !strings.Contains(note, "39200") {
		t.Fatalf("fallback EADDRINUSE = (%q, %q, %v)", fb, note, ok)
	}
	if _, _, ok := fallbackListenAddr("127.0.0.1:39200", errors.New("permission denied")); ok {
		t.Fatal("non-EADDRINUSE error must not trigger fallback")
	}
	if _, _, ok := fallbackListenAddr("127.0.0.1:0", syscall.EADDRINUSE); ok {
		t.Fatal("ephemeral :0 must not fallback again")
	}
}

func TestResolvePlatformPathsAndPrepareRemindersMobileDir(t *testing.T) {
	dir := t.TempDir()
	cfgPath, remPath := resolvePlatformPaths("", dir)
	if cfgPath != filepath.Join(dir, "config.json") || remPath != filepath.Join(dir, "reminders.json") {
		t.Fatalf("mobile paths = (%q, %q)", cfgPath, remPath)
	}

	boot := prepareReminders(context.Background(), reminderBootOptions{
		provider:           config.LocalConfigProvider{Path: cfgPath},
		defaultPersistPath: remPath,
	})
	defer boot.service.Close()

	if boot.configInvalid {
		t.Fatalf("missing config on first run must not be invalid: %s", boot.configProblem)
	}
	if got := boot.capsHolder.Load().caps.Reminders.PersistTo; got != remPath {
		t.Fatalf("mobile PersistTo = %q, want %q", got, remPath)
	}
	if boot.starter == nil {
		t.Fatal("valid first-run boot must return a non-nil reminder starter")
	}
}

func TestPrepareRemindersInvalidConfigStaysFailSafe(t *testing.T) {
	dir := t.TempDir()
	badCfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(badCfg, []byte(`{"apiKey":"x","unknownKey":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	boot := prepareReminders(context.Background(), reminderBootOptions{
		provider: config.LocalConfigProvider{Path: badCfg},
	})
	defer boot.service.Close()

	if !boot.configInvalid {
		t.Fatal("invalid config JSON must set configInvalid=true")
	}
	if boot.starter != nil {
		t.Fatal("invalid config must NOT return a reminder starter")
	}
	sc := boot.capsHolder.Load().caps
	if sc.Reminders.Enabled || sc.MCP.Enabled || sc.ScreenCapture.Enabled || sc.InputControl.Enabled {
		t.Fatalf("fail-safe capabilities must disable all switches: %+v", sc)
	}
}

func TestScopeHostPickersLocationAndDeviceOps(t *testing.T) {
	sh := newScopeHost(nil)
	store := appserver.NewPickedStore()
	defer store.Close()
	sh.SetPickedStore(store)

	var lastBarMode string
	var lastHaptic string
	var dismissedKB, exited bool

	sh.Attach(scopeOps{
		post: func(fn func()) bool {
			go fn()
			return true
		},
		notificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:       func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		requestPermission:      func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		showNotification: func(_ core.Notification, done func(bool)) error {
			done(true)
			return nil
		},
		deviceStatus: func(bool) (host.DeviceStatus, <-chan float64) {
			b := 75
			c := false
			return host.DeviceStatus{Platform: "ios", Model: "iPhone16", Battery: &b, Charging: &c, Connected: true, Network: "wifi", Foreground: true}, nil
		},
		setStatusBar:    func(mode string, _ *bool) { lastBarMode = mode },
		playHaptic:      func(style string) { lastHaptic = style },
		dismissKeyboard: func() { dismissedKB = true },
		exitApp:         func() { exited = true },
		locate: func(done func(core.LocationFix, error)) {
			done(core.LocationFix{
				Latitude:           35.6995,
				Longitude:          139.771,
				HorizontalAccuracy: core.SensorNumber{Value: 12, Valid: true},
			}, nil)
		},
		pickImages: func(_ core.PickOptions, done func([]core.PickedFile)) {
			done([]core.PickedFile{{Name: "photo.jpg", MIME: "image/jpeg", Data: []byte("JPEG")}})
		},
		pickFiles: func(_ core.PickFilesOptions, done func([]core.File, error)) {
			tmp := filepath.Join(t.TempDir(), "song.mp3")
			_ = os.WriteFile(tmp, []byte("MP3"), 0o600)
			done([]core.File{{Name: "song.mp3", MIME: "audio/mpeg", Path: tmp, Size: 3, Temporary: true}}, nil)
		},
		takePhoto: func(_ core.PhotoOptions, done func(*core.PickedFile, error)) {
			done(&core.PickedFile{Name: "cam.jpg", MIME: "image/jpeg", Data: []byte("CAM")}, nil)
		},
		canInstallPackages:  func(done func(bool)) { done(true) },
		openInstallSettings: func(done func(bool)) { done(true) },
	})

	dev, err := sh.DeviceStatus()
	if err != nil || dev.Model != "iPhone16" || dev.Battery == nil || *dev.Battery != 75 {
		t.Fatalf("DeviceStatus = %+v err=%v", dev, err)
	}
	if err := sh.SetStatusBar("dark-surface", nil); err != nil || lastBarMode != "dark-surface" {
		t.Fatalf("SetStatusBar err=%v mode=%q", err, lastBarMode)
	}
	if err := sh.PlayHaptic("light"); err != nil || lastHaptic != "light" {
		t.Fatalf("PlayHaptic err=%v style=%q", err, lastHaptic)
	}
	if err := sh.HideKeyboard(); err != nil || !dismissedKB {
		t.Fatalf("HideKeyboard err=%v dismissed=%v", err, dismissedKB)
	}
	loc, err := sh.Locate()
	if err != nil || loc.Latitude != 35.6995 || loc.Accuracy != 12 {
		t.Fatalf("Locate = %+v err=%v", loc, err)
	}
	imgs, err := sh.PickImages(host.PickImagesRequest{Multiple: false})
	if err != nil || len(imgs) != 1 || !strings.HasPrefix(imgs[0].URL, "/api/system/picked/") {
		t.Fatalf("PickImages = %+v err=%v", imgs, err)
	}
	files, err := sh.PickFiles(host.PickFilesRequest{Types: []string{"audio/*"}})
	if err != nil || len(files) != 1 || files[0].MIME != "audio/mpeg" {
		t.Fatalf("PickFiles = %+v err=%v", files, err)
	}
	photo, err := sh.TakePhoto(host.TakePhotoRequest{MaxDimension: 1280})
	if err != nil || photo == nil || photo.Name != "cam.jpg" {
		t.Fatalf("TakePhoto = %+v err=%v", photo, err)
	}
	if can, err := sh.CanInstallPackages(); err != nil || !can {
		t.Fatalf("CanInstallPackages = %v err=%v", can, err)
	}
	if err := sh.ExitApp(); err != nil || !exited {
		t.Fatalf("ExitApp err=%v exited=%v", err, exited)
	}
}

func TestShellSystemHostUpdateCapabilitiesWithoutLocalConfig(t *testing.T) {
	dir := t.TempDir()
	provider := config.LocalConfigProvider{Path: filepath.Join(dir, "missing.json")}
	boot := prepareReminders(context.Background(), reminderBootOptions{
		provider:           provider,
		defaultPersistPath: filepath.Join(dir, "reminders.json"),
	})
	defer boot.service.Close()

	reg := mcp.NewRegistry()
	srv := mcp.NewServer(mcp.ServerOptions{
		Registry: reg,
		Capture:  func() any { return boot.capsHolder.Load() },
	})
	sh := &shellSystemHost{
		provider:    provider,
		capsHolder:  boot.capsHolder,
		reminders:   boot.service,
		mcpRegistry: reg,
		mcpServer:   srv,
		platform:    "macos",
	}

	snap, err := sh.UpdateCapabilities(map[string]any{
		"reminders": map[string]any{"sound": false},
	})
	if err != nil {
		t.Fatalf("UpdateCapabilities in cloud-only mode (no local config.json) failed: %v", err)
	}
	if snap.Capabilities.Reminders.Sound {
		t.Fatal("expected reminders.sound to be false after update")
	}

	// Reminders CRUD works even without local config.json.
	rem, err := sh.CreateReminder(system.CreateInput{
		Title: "测试",
		Body:  "喝水",
		At:    time.Now().Add(time.Hour).Format(time.RFC3339),
	})
	if err != nil || rem.ID == "" {
		t.Fatalf("CreateReminder failed: %+v err=%v", rem, err)
	}
	if len(sh.ListReminders()) != 1 {
		t.Fatalf("expected 1 reminder, got %d", len(sh.ListReminders()))
	}
}

func TestResolveNotificationPressNavigatesToStageWithRemindersFallback(t *testing.T) {
	// Known reminder ID navigates to "/" (stage) with reminder title and body.
	lookup := func(remID string) (string, string, bool) {
		if remID == "rem-1" {
			return "牧濑红莉栖", "「约定的时间到了哦：喝水」", true
		}
		return "", "", false
	}
	act := resolveNotificationPress("amadeus:reminder:rem-1", lookup)
	if !act.Handled || act.Path != "/" || act.ReminderID != "rem-1" || act.ReminderBody != "「约定的时间到了哦：喝水」" {
		t.Fatalf("known reminder press = %+v", act)
	}

	// Missing/deleted reminder falls back to "/reminders".
	missing := resolveNotificationPress("amadeus:reminder:gone", lookup)
	if !missing.Handled || missing.Path != "/reminders" {
		t.Fatalf("missing reminder press = %+v, want fallback /reminders", missing)
	}

	// Bare prefix without ID falls back to "/reminders".
	bare := resolveNotificationPress("amadeus:reminder:", lookup)
	if !bare.Handled || bare.Path != "/reminders" {
		t.Fatalf("bare reminder press = %+v, want fallback /reminders", bare)
	}

	// Non-reminder notification is ignored.
	other := resolveNotificationPress("amadeus:notify", lookup)
	if other.Handled {
		t.Fatalf("non-reminder notification must not be handled: %+v", other)
	}

	// reminderBubbleHost records delivered reminder copy and publishes to StageStateHub.
	hub := newStageStateHub(nil)
	authorizeTestQuotes(t, hub)
	h := newScopeHost(nil)
	h.SetStageHub(hub)
	h.ownReminder("rem-2", hub.Snapshot().Subject)
	var notified system.Notification
	inner := &stubReminderNotifyHost{onNotify: func(n system.Notification) error { notified = n; return nil }}
	bh := newReminderBubbleHost(inner, hub)
	if err := bh.Notify(system.Notification{
		ID:    "amadeus:reminder:rem-2",
		Title: "牧濑红莉栖",
		Body:  "「约定的时间到了哦：做实验」",
	}); err != nil {
		t.Fatal(err)
	}
	if notified.ID != "amadeus:reminder:rem-2" {
		t.Fatalf("inner Notify not called: %+v", notified)
	}
	title, body, ok := bh.Lookup("rem-2")
	if !ok || title != "牧濑红莉栖" || body != "「约定的时间到了哦：做实验」" {
		t.Fatalf("Lookup(rem-2) = (%q, %q, %v)", title, body, ok)
	}
	if got := hub.Snapshot().ReminderText; got != "「约定的时间到了哦：做实验」" {
		t.Fatalf("stageHub ReminderText = %q", got)
	}
	h.forgetReminder("rem-2")
	if _, _, ok := bh.Lookup("rem-2"); ok || hub.Snapshot().ReminderText != "" {
		t.Fatal("deleted reminder exposed")
	}
}

type stubReminderNotifyHost struct {
	onNotify func(system.Notification) error
}

func (s *stubReminderNotifyHost) Notify(n system.Notification) error { return s.onNotify(n) }
func (s *stubReminderNotifyHost) NotificationPermission() (string, error) {
	return "granted", nil
}
func (s *stubReminderNotifyHost) RequestNotificationPermission() (string, error) {
	return "granted", nil
}
func (s *stubReminderNotifyHost) PermissionStatus(string) (string, error)     { return "granted", nil }
func (s *stubReminderNotifyHost) RequestPermission(string) (string, error)    { return "granted", nil }
func (s *stubReminderNotifyHost) OpenPermissionSettings(string) (bool, error) { return true, nil }
func (s *stubReminderNotifyHost) OpenURL(string) error                        { return nil }
func (s *stubReminderNotifyHost) ClipboardRead() (string, error)              { return "", nil }
func (s *stubReminderNotifyHost) ClipboardWrite(string) error                 { return nil }

func TestResolveNotificationPressCallMeAndReminderUnchanged(t *testing.T) {
	// amadeus:callme → stage with call flag; no reminder fields.
	act := resolveNotificationPress("amadeus:callme", nil)
	if !act.Handled || !act.CallMe || act.Path != "/" || act.ReminderID != "" {
		t.Fatalf("resolveNotificationPress(amadeus:callme) = %+v", act)
	}
	// A different amadeus:callme* ID is not misrouted (exact match only).
	if got := resolveNotificationPress("amadeus:callme:extra", nil); got.Handled {
		t.Fatalf("amadeus:callme:extra must not be handled as call: %+v", got)
	}
	// Reminder lookups still work exactly as before.
	lookup := func(remID string) (string, string, bool) {
		if remID == "rem-9" {
			return "牧濑红莉栖", "「喝水」", true
		}
		return "", "", false
	}
	r := resolveNotificationPress("amadeus:reminder:rem-9", lookup)
	if !r.Handled || r.CallMe || r.Path != "/" || r.ReminderID != "rem-9" {
		t.Fatalf("reminder press changed: %+v", r)
	}
	// C13: amadeus:videowatch:* notification press is handled and navigates to /chat.
	vw := resolveNotificationPress("amadeus:videowatch:5", nil)
	if !vw.Handled || !vw.VideoWatch || vw.Path != "/chat" {
		t.Fatalf("resolveNotificationPress(amadeus:videowatch:5) = %+v", vw)
	}
}

func TestCapabilitiesPersistWithoutConfigJSONAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	provider := config.LocalConfigProvider{Path: cfgPath}

	// Cold start #1 without config.json (simulating fresh mobile install / cloud-only providers.json).
	boot1 := prepareReminders(context.Background(), reminderBootOptions{
		provider:           provider,
		defaultPersistPath: filepath.Join(dir, "reminders.json"),
	})
	defer boot1.service.Close()

	sh1 := &shellSystemHost{
		provider:   provider,
		capsHolder: boot1.capsHolder,
		reminders:  boot1.service,
		platform:   "android",
		screenCapFn: func(string, string) screenCaptureCapability {
			return screenCaptureCapability{Supported: true, Modes: []string{"pick"}}
		},
	}

	snap1, err := sh1.UpdateCapabilities(map[string]any{
		"reminders":     map[string]any{"sound": false},
		"screenCapture": map[string]any{"enabled": true},
		"fun": map[string]any{
			"callMe":     map[string]any{"enabled": true, "wakingHours": "09:00-22:00"},
			"videoWatch": map[string]any{"enabled": false, "thresholds": []any{10, 20}},
		},
	})
	if err != nil {
		t.Fatalf("C2: UpdateCapabilities without config.json failed: %v", err)
	}
	if !snap1.Capabilities.ScreenCapture.Enabled || !snap1.Capabilities.Fun.CallMe.Enabled || snap1.Capabilities.Fun.VideoWatch.Enabled || snap1.Capabilities.Reminders.Sound {
		t.Fatalf("C2: unexpected snapshot after update: %+v", snap1.Capabilities)
	}
	// config.json must still NOT exist (so cloud/providers.json mode is undisturbed),
	// while capabilities.json sidecar exists.
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("C2: config.json should not be created in sidecar mode, stat err=%v", err)
	}
	sidecarPath, err := provider.CapabilitiesSidecarPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sidecarPath); err != nil {
		t.Fatalf("C2: expected capabilities.json sidecar at %s: %v", sidecarPath, err)
	}

	// Simulate cold restart #2 against the same directory (still no config.json).
	boot2 := prepareReminders(context.Background(), reminderBootOptions{
		provider:           provider,
		defaultPersistPath: filepath.Join(dir, "reminders.json"),
	})
	defer boot2.service.Close()

	reloaded := boot2.capsHolder.Load().caps
	if reloaded.Reminders.Sound {
		t.Fatal("C2: reminders.sound=false lost after restart")
	}
	if !reloaded.ScreenCapture.Enabled {
		t.Fatal("C2: screenCapture.enabled=true lost after restart")
	}
	if !reloaded.Fun.CallMe.Enabled || reloaded.Fun.CallMe.WakingHours != "09:00-22:00" {
		t.Fatalf("C2: fun.callMe lost after restart: %+v", reloaded.Fun.CallMe)
	}
	if reloaded.Fun.VideoWatch.Enabled || len(reloaded.Fun.VideoWatch.Thresholds) != 2 || reloaded.Fun.VideoWatch.Thresholds[0] != 10 {
		t.Fatalf("C2: fun.videoWatch lost after restart: %+v", reloaded.Fun.VideoWatch)
	}
}

func TestRequestPermissionUsageStatsAndCapabilitiesPreservesMobilePermissions(t *testing.T) {
	sh := newScopeHost(nil)
	vw := newMobileVideoWatchController(mobileVideoWatchOptions{
		Supported: true,
		CallHost: func(method string, _ any, _ time.Duration, done func([]byte, error)) {
			switch method {
			case "usageStats.openSettings":
				done([]byte(`{"opened":true}`), nil)
			case "usageStats.status":
				done([]byte(`{"supported":true,"enabled":true,"permission":"granted","permissionGranted":true,"running":true}`), nil)
			}
		},
	})
	sh.SetVideoWatchController(vw)

	// C13: RequestPermission("usageStats") must not return "unknown permission".
	st, err := sh.RequestPermission("usageStats")
	if err != nil {
		t.Fatalf("C13: RequestPermission(usageStats) failed: %v", err)
	}
	if st != "granted" {
		t.Fatalf("C13: RequestPermission(usageStats) = %q, want granted", st)
	}
	sh.setCachedPerm("overlay", "granted")

	// C13: buildCapabilitiesSnapshot preserves overlay & usageStats permissions.
	snap := buildCapabilitiesSnapshot(
		"android",
		config.DefaultSystemCapabilities(),
		0,
		"",
		true,
		0,
		"",
		sh.CachedPermissions(),
		false,
	)
	if snap.Permissions["overlay"] != "granted" || snap.Permissions["usageStats"] != "granted" {
		t.Fatalf("C13: Capabilities().Permissions dropped mobile perms: %+v", snap.Permissions)
	}
}

func TestSidecarCorruptBackupFailSafeNoResurrectionAndStatError(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	provider := config.LocalConfigProvider{Path: cfgPath}
	sidecarPath, err := provider.CapabilitiesSidecarPath()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Corrupt capabilities.json is explicitly backed up to capabilities.json.corrupt-*
	// and falls back to fail-safe defaults (instead of silently reviving or bricking mobile).
	if err := os.WriteFile(sidecarPath, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	boot := prepareReminders(context.Background(), reminderBootOptions{
		provider:           provider,
		defaultPersistPath: filepath.Join(dir, "reminders.json"),
	})
	defer boot.service.Close()

	if boot.configInvalid {
		t.Fatalf("corrupt sidecar after backup should recover cleanly, got invalid=%v problem=%q", boot.configInvalid, boot.configProblem)
	}
	sc := boot.capsHolder.Load().caps
	if sc.Reminders.Enabled || sc.ScreenCapture.Enabled || sc.MCP.Enabled {
		t.Fatalf("corrupt sidecar must fall back to fail-safe disabled capabilities, got %+v", sc)
	}
	if _, err := os.Stat(sidecarPath); !os.IsNotExist(err) {
		t.Fatalf("corrupt capabilities.json should have been moved aside, stat err=%v", err)
	}
	backups, _ := filepath.Glob(sidecarPath + ".corrupt-*")
	if len(backups) != 1 {
		t.Fatalf("expected 1 corrupt sidecar backup file, found %v", backups)
	}

	// 2. Old sidecar must NOT resurrect if config.json is created, updated, and later removed.
	if err := provider.SaveSystemCapabilitiesSidecar(config.SystemCapabilities{
		ScreenCapture: config.ScreenCaptureConfig{Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"apiKey":"test","role":{"name":"Kurisu","systemPrompt":"You are Kurisu."},"systemCapabilities":{"screenCapture":{"enabled":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bootCfg := prepareReminders(context.Background(), reminderBootOptions{
		provider:           provider,
		defaultPersistPath: filepath.Join(dir, "reminders.json"),
	})
	defer bootCfg.service.Close()
	if _, err := os.Stat(sidecarPath); !os.IsNotExist(err) {
		t.Fatalf("valid config.json startup must remove obsolete sidecar, stat err=%v", err)
	}
	// Even if a sidecar reappears before UpdateCapabilities against config.json, saving config.json removes it.
	if err := provider.SaveSystemCapabilitiesSidecar(config.SystemCapabilities{
		ScreenCapture: config.ScreenCaptureConfig{Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	sh := &shellSystemHost{
		provider:   provider,
		capsHolder: bootCfg.capsHolder,
		reminders:  bootCfg.service,
		platform:   "android",
	}
	if _, err := sh.UpdateCapabilities(map[string]any{"reminders": map[string]any{"sound": false}}); err != nil {
		t.Fatalf("UpdateCapabilities with config.json failed: %v", err)
	}
	if _, err := os.Stat(sidecarPath); !os.IsNotExist(err) {
		t.Fatalf("saving config.json must remove obsolete sidecar to prevent resurrection, stat err=%v", err)
	}
	// Deleting config.json now must NOT resurrect screenCapture.enabled=false.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	bootAfterDel := prepareReminders(context.Background(), reminderBootOptions{
		provider:           provider,
		defaultPersistPath: filepath.Join(dir, "reminders.json"),
	})
	defer bootAfterDel.service.Close()
	if !bootAfterDel.capsHolder.Load().caps.ScreenCapture.Enabled {
		t.Fatal("obsolete sidecar resurrected after config.json deletion")
	}

	// 3. Non-NotExist os.Stat error (e.g. parent path is a regular file -> ENOTDIR) MUST return an error, not silently succeed.
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badProvider := config.LocalConfigProvider{Path: filepath.Join(blocker, "config.json")}
	shBad := &shellSystemHost{
		provider:   badProvider,
		capsHolder: bootAfterDel.capsHolder,
		reminders:  bootAfterDel.service,
		platform:   "android",
	}
	if _, err := shBad.UpdateCapabilities(map[string]any{"reminders": map[string]any{"sound": false}}); err == nil {
		t.Fatal("UpdateCapabilities must return error on non-NotExist os.Stat failure instead of silently dropping persistence")
	}
}

func TestCachedCanPinAndCachedPipStatusFirstFrameUnknownThenInitialized(t *testing.T) {
	var nb *platform.NativeBridge
	var app *nsgotest.App
	canPinRelease := make(chan struct{})
	pipRelease := make(chan struct{})

	embeddedHost := core.NewHost()
	embeddedHost.Handle("amadeus.ping", func(call *core.HostCall) {
		call.Resolve(map[string]any{"ok": true, "pipSupported": true})
	})
	embeddedHost.Handle("widget.canPin", func(call *core.HostCall) {
		go func() {
			<-canPinRelease
			call.Resolve(map[string]any{"supported": true})
		}()
	})
	embeddedHost.Handle("pip.status", func(call *core.HostCall) {
		go func() {
			<-pipRelease
			call.Resolve(map[string]any{"ok": true, "supported": true, "enabled": false, "inCall": false, "active": false})
		}()
	})

	app = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		nb = platform.NewNativeBridge(cx)
		return core.View{Children: []core.Node{core.Text{Content: "root"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Host(embeddedHost))
	app.Settle()

	if !nb.WaitEmbeddedHost(2 * time.Second) {
		t.Fatal("expected embedded host ping to succeed")
	}
	if sup, known := nb.HostPipSupported(); !known || !sup {
		t.Fatalf("HostPipSupported = (%v, %v), want (true, true)", sup, known)
	}

	sh := newScopeHost(nil)
	sh.SetNativeBridge(nb)
	cacheUpdates := make(chan struct{}, 4)
	sh.SetOnHostCacheUpdated(func() {
		select {
		case cacheUpdates <- struct{}{}:
		default:
		}
	})

	// First frame before IPC resolves: MUST report unknown instead of misleading false/true.
	canPin, known := sh.CachedCanPinAndroidWidgetState(amadeusWidgetKind)
	if known || canPin {
		t.Fatalf("first-frame CachedCanPinAndroidWidgetState = (%v, %v), want (false, false/unknown)", canPin, known)
	}
	pipSt, pipKnown := sh.CachedPipStatus()
	if pipKnown || pipSt.Enabled {
		t.Fatalf("first-frame CachedPipStatus = (%+v, %v), want enabled=false and known=false (not optimistic true)", pipSt, pipKnown)
	}

	// Verify WidgetCap and PipCap expose explicit unknown status on first frame.
	wc := newMobileWidgetController(mobileWidgetControllerOptions{
		CachedCanPinStateFn: sh.CachedCanPinAndroidWidgetState,
		AvailableFn:         func() bool { return true },
	})
	if wcap := wc.CapabilitySnapshot(); wcap.CanPinStatus != "unknown" {
		t.Fatalf("first-frame WidgetCap.CanPinStatus = %q, want unknown", wcap.CanPinStatus)
	}

	// Release background probes and settle engine to let CallHost callbacks run.
	close(canPinRelease)
	close(pipRelease)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.Settle()
		_, wKnown := sh.CachedCanPinAndroidWidgetState(amadeusWidgetKind)
		_, pKnown := sh.CachedPipStatus()
		if wKnown && pKnown {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	canPin, known = sh.CachedCanPinAndroidWidgetState(amadeusWidgetKind)
	if !known || !canPin {
		t.Fatalf("post-warmup CachedCanPinAndroidWidgetState = (%v, %v), want (true, true)", canPin, known)
	}
	if wcap := wc.CapabilitySnapshot(); wcap.CanPinStatus != "supported" || !wcap.CanPin {
		t.Fatalf("post-warmup WidgetCap = %+v, want CanPin=true CanPinStatus=supported", wcap)
	}
	pipSt, pipKnown = sh.CachedPipStatus()
	if !pipKnown || !pipSt.Supported || pipSt.Enabled {
		t.Fatalf("post-warmup CachedPipStatus = (%+v, %v), want Supported=true Enabled=false known=true", pipSt, pipKnown)
	}
	if len(cacheUpdates) == 0 {
		t.Fatal("expected onHostCacheUpdated to notify after background probes completed")
	}
}

func TestBridgeEmbeddedNegotiationOnlyAfterPing(t *testing.T) {
	for _, advertised := range []bool{false, true} {
		var nb *platform.NativeBridge
		h := core.NewHost()
		h.Handle("amadeus.ping", func(call *core.HostCall) { call.Resolve(map[string]any{"bridgeV2": advertised}) })
		var steps []string
		h.Handle("bridge.control/v2", func(call *core.HostCall) {
			frame, err := host.ParseEnvelopeV2([]byte(call.Data.(string)))
			if err != nil {
				t.Fatal(err)
			}
			steps = append(steps, frame.Op)
			frame.Kind, frame.ID, frame.ReplyTo, frame.Payload = "response", "reply", frame.ID, nil
			frame.Result = json.RawMessage(`{"ok":true,"version":2}`)
			call.Resolve(frame)
		})
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node { nb = platform.NewNativeBridge(cx); return core.View{} }, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Host(h))
		app.Settle()
		if nb.HostBridgeV2() != advertised || advertised && strings.Join(steps, ",") != "bridge.negotiate,bridge.ready,bridge.ack" || !advertised && len(steps) != 0 {
			t.Fatal(advertised, steps)
		}
	}
}
func TestBridgeCancelledNativeQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	h := newScopeHost(nil)
	var pending func()
	called := false
	h.Attach(scopeOps{post: func(fn func()) bool { pending = fn; cancel(); return true }, openURL: func(s string, done func(bool)) { called = true; done(true) }})
	if _, err := h.OpenURLContext(ctx, "https://example.test"); err == nil {
		t.Fatal("accepted cancelled work")
	}
	pending()
	if called {
		t.Fatal("stale UI action")
	}
}

func TestBridgeBootstrapOnTopFrame(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	js := NativeBridgeScript(BridgeScriptOptions{Origin: "http://127.0.0.1:8111", Ticket: "private", UIProof: "gesture"})
	test := `
const assert = require("node:assert/strict");
const hooks = {}, packets = [];
global.window = {top:{},addEventListener:(key,fn)=>{hooks[key]=fn},nsgo:{postMessage:s=>packets.push(JSON.parse(s))}};
global.location = {origin:"http://127.0.0.1:8111",hash:"#/settings/abilities"};
global.document = {hidden:false};
global.localStorage = {getItem:()=> "person"};
function install(){` + js + `}
install(); assert.equal(window.__AMADEUS_NATIVE__,undefined);
window.top=window; location.origin="https://remote.test"; install();
assert.equal(window.__AMADEUS_NATIVE__,undefined);
location.origin="http://127.0.0.1:8111";install();
const api=window.__AMADEUS_NATIVE__;
assert.equal(api.ticket,undefined);
const post = () => api.postV2(JSON.stringify({v:2,kind:"request",op:"bridge.writer"}));
assert.throws(post, {code:"DENIED"});
hooks.click({isTrusted:true});post();
assert.equal(packets[0].ticket,"private");
assert.equal(packets[0].uiProof,"gesture");
assert.throws(()=>api.postV2('{"v":2,"kind":"request","op":"bridge.writer","uiProof":"fake"}'),{code:"DENIED"});
api.call("system.capabilities",{});
assert.equal(packets[1].account,"person");
hooks.message({data:{id:packets[1].id,ok:true,result:{}}});
const diagnostic = action => api.call("diagnostics.local",{action});
assert.rejects(diagnostic("export"));
location.hash="#/settings";
document.hidden=true;
assert.rejects(diagnostic("clear"));
document.hidden=false;
hooks.click({isTrusted:true});
diagnostic("export");
assert.equal(packets.length,3);
assert.equal(packets[2].uiProof,"gesture");
hooks.message({data:{id:packets[2].id,ok:true,result:{}}});
assert.rejects(diagnostic("export"));
assert.equal(packets.length,3);
const readScreen = () => api.postV2(JSON.stringify({v:2,kind:"request",op:"device.status",payload:{screenOnce:true}}));
assert.throws(readScreen, {code:"DENIED"});
hooks.click({isTrusted:true});readScreen();
assert.equal(packets[3].uiProof,"gesture");
assert.throws(readScreen, {code:"DENIED"});
assert.rejects(api.call("device.status",{screenOnce:true}));
hooks.click({isTrusted:true});api.call("device.status",{screenOnce:true});
assert.equal(packets[4].uiProof,"gesture");
hooks.message({data:{id:packets[4].id,ok:true,result:{}}});
`
	if out, err := exec.Command(node, "-e", test).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
