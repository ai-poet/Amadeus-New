package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/project"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/nsgo-dev/nsgo/updater/updatekey"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func TestNSGoYAMLUpdatesConfigAndVersionAlignment(t *testing.T) {
	cfg, err := project.Load(".")
	if err != nil {
		t.Fatalf("project.Load(cmd/amadeus-nsgo) failed: %v", err)
	}
	if strings.TrimSpace(cfg.Updates.Key) == "" {
		t.Fatal("nsgo.yaml updates.key is empty")
	}
	pub, err := updatekey.ParsePublic(cfg.Updates.Key)
	if err != nil {
		t.Fatalf("nsgo.yaml updates.key is not a valid NSGo public key: %v", err)
	}
	if pub.Algorithm() != updatekey.Ed25519 {
		t.Fatalf("updates.key algorithm = %q, want ed25519", pub.Algorithm())
	}
	if cfg.Updates.Key != updatePublicKey || cfg.ID != updateAppID {
		t.Fatal("update trust anchor drift")
	}
	if pub.ID() != "41be6e13f1aef0b1" {
		t.Fatalf("updates.key ID = %q, want 41be6e13f1aef0b1", pub.ID())
	}
	if cfg.Releases.GitHub != "ai-poet/Amadeus-New" {
		t.Fatalf("release.github = %q, want ai-poet/Amadeus-New", cfg.Releases.GitHub)
	}
	if cfg.Updates.Channel != project.ChannelDirect {
		t.Fatalf("updates.channel = %q, want direct", cfg.Updates.Channel)
	}
	if cfg.Updates.Automatic == nil || !*cfg.Updates.Automatic {
		t.Fatal("updates.automatic must be explicitly true")
	}
	if cfg.Updates.LegacyAppcasts == nil || *cfg.Updates.LegacyAppcasts {
		t.Fatal("updates.legacy_appcasts must be explicitly false")
	}

	// Verify version & build_number stay aligned across nsgo.yaml, main.go, and android-host/app/build.gradle.kts.
	if cfg.Version != appVersion {
		t.Fatalf("nsgo.yaml version = %q, main.go appVersion = %q", cfg.Version, appVersion)
	}
	if strconv.Itoa(cfg.BuildNumber) != appBuild {
		t.Fatalf("nsgo.yaml build_number = %d, main.go appBuild = %q", cfg.BuildNumber, appBuild)
	}

	gradleBytes, err := os.ReadFile(filepath.Join("..", "..", "android-host", "app", "build.gradle.kts"))
	if err != nil {
		t.Fatalf("read android-host/app/build.gradle.kts: %v", err)
	}
	gradle := string(gradleBytes)
	verNameRe := regexp.MustCompile(`versionName\s*=\s*"([^"]+)"`)
	verCodeRe := regexp.MustCompile(`versionCode\s*=\s*(\d+)`)
	if m := verNameRe.FindStringSubmatch(gradle); len(m) < 2 || m[1] != appVersion {
		t.Fatalf("build.gradle.kts versionName = %v, want %q", m, appVersion)
	}
	if m := verCodeRe.FindStringSubmatch(gradle); len(m) < 2 || m[1] != appBuild {
		t.Fatalf("build.gradle.kts versionCode = %v, want %q", m, appBuild)
	}

	// Ensure no private key file accidentally lives in the repo root or cmd/amadeus-nsgo.
	for _, dir := range []string{".", filepath.Join("..", "..")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := strings.ToLower(e.Name())
			if strings.HasSuffix(name, "-updates.key") || strings.HasSuffix(name, ".secret.key") || strings.HasSuffix(name, ".p12") || strings.HasSuffix(name, ".pfx") || strings.HasSuffix(name, ".keystore") {
				t.Fatalf("unexpected secret/key file inside repository: %s", filepath.Join(dir, e.Name()))
			}
		}
	}
}

func newTestUpdaterScopeHost(t *testing.T, ops scopeOps) *ScopeHost {
	if ops.post == nil {
		ops.post = func(fn func()) bool {
			go fn()
			return true
		}
	}
	if ops.notificationPermission == nil {
		ops.notificationPermission = func(done func(core.NotificationPermission)) {
			done(core.NotificationsGranted)
		}
	}
	if ops.permissionStatus == nil {
		ops.permissionStatus = func(_ core.Permission, done func(core.PermissionStatus)) {
			done(core.PermissionGranted)
		}
	}
	h := newScopeHost(func() host.CapabilitiesSnapshot {
		return host.CapabilitiesSnapshot{Version: host.FormatVersion, Platform: "macos"}
	})
	h.timeout = 2 * time.Second
	h.updates = &updateGate{path: filepath.Join(t.TempDir(), "update.v1.json")}
	h.Attach(ops)
	return h
}

func TestScopeHostNativeUpdaterStatusCheckInstallAndPrefs(t *testing.T) {
	origOS := updaterTargetOS
	defer func() { updaterTargetOS = origOS }()
	updaterTargetOS = func() string { return "darwin" }

	var mu sync.Mutex
	curState := updater.State{
		Capability: updater.Capability{
			Managed:  updater.ManagedSelf,
			Channels: true,
			Origin: updater.Origin{
				Kind:     updater.OriginBundle,
				Direct:   true,
				Writable: true,
			},
		},
		AutomaticChecks:    true,
		AutomaticDownloads: false,
		Channel:            "",
		Phase:              updater.PhaseIdle,
	}

	downloadCalled := false
	installCalled := false
	installOnQuitCalled := false
	restartCalled := false
	openedURL := ""

	nextUpdate := updater.Update{
		App:     "Amadeus",
		Current: "2.0.0-alpha-5",
		Release: updater.Release{
			Version:   "2.1.0",
			Build:     "210",
			Published: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC),
			Page:      "https://github.com/ai-poet/Amadeus-New/releases/tag/v2.1.0",
		},
		Releases: []updater.Release{
			{
				Version: "2.1.0",
				Build:   "210",
				Page:    "https://github.com/ai-poet/Amadeus-New/releases/tag/v2.1.0",
				Notes:   updater.Notes{Language: "zh-Hans", Size: 64},
			},
			{
				Version: "2.0.1",
				Build:   "201",
				Notes:   updater.Notes{Language: "zh-Hans", Markdown: "- 修复桌宠气泡定位"},
			},
		},
		Size:    42 * 1024 * 1024,
		Managed: updater.ManagedSelf,
	}

	path := filepath.Join(t.TempDir(), "verified.dmg")
	data := make([]byte, nextUpdate.Size)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	c := updateCandidate{Build: "210", Version: "2.1.0", Kind: "dmg", URL: releaseRoot + "latest/download/verified.dmg", Size: nextUpdate.Size, ArtifactHash: digest(data), Expires: time.Now().Add(time.Hour)}
	h := newTestUpdaterScopeHost(t, scopeOps{
		updaterProfile: func() string { return "opaque" },
		updaterStaged: func() (core.UpdateCheck, string, bool) {
			return core.UpdateCheck{Version: c.Version, Download: c.URL, SHA256: c.ArtifactHash, Size: c.Size}, path, true
		},
		updaterDiscard: func() { _ = os.Remove(path) },
		updaterStatus: func() updater.State {
			mu.Lock()
			defer mu.Unlock()
			return curState
		},
		updaterFind: func(background bool, done func(updater.Update)) {
			mu.Lock()
			u := nextUpdate
			curState.Available = u.Release
			curState.Releases = u.Releases
			curState.LastCheck = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
			mu.Unlock()
			done(u)
		},
		updaterLoadNotes: func(n updater.Notes, done func(string, error)) {
			done("- 新增跨端能力矩阵与原生自动更新", nil)
		},
		updaterDownload: func(u updater.Update, done func(error)) {
			mu.Lock()
			downloadCalled = true
			curState.Phase = updater.PhaseReady
			curState.Loaded = u.Size
			curState.Total = u.Size
			mu.Unlock()
			done(nil)
		},
		updaterInstall: func(done func(error)) {
			mu.Lock()
			installCalled = true
			curState.Phase = updater.PhaseIdle
			mu.Unlock()
			done(nil)
		},
		updaterInstallOnQuit: func() {
			mu.Lock()
			installOnQuitCalled = true
			mu.Unlock()
		},
		updaterSetAutoChecks: func(on bool) {
			mu.Lock()
			curState.AutomaticChecks = on
			mu.Unlock()
		},
		updaterSetAutoDownloads: func(on bool) {
			mu.Lock()
			curState.AutomaticDownloads = on
			mu.Unlock()
		},
		updaterSetChannel: func(ch string) {
			mu.Lock()
			curState.Channel = ch
			curState.Available = updater.Release{}
			curState.Releases = nil
			mu.Unlock()
		},
		requestRestart: func() {
			mu.Lock()
			restartCalled = true
			mu.Unlock()
		},
		openURL: func(u string, done func(bool)) {
			mu.Lock()
			openedURL = u
			mu.Unlock()
			done(true)
		},
	})

	h.updates.candidates = []updateCandidate{c}
	// 1. Status mapping
	st, err := h.AppUpdateStatus()
	if err != nil {
		t.Fatalf("AppUpdateStatus: %v", err)
	}
	if !st.Supported || st.Managed != "self" || !st.Channels || !st.AutomaticChecks || st.AutomaticDownloads {
		t.Fatalf("unexpected initial status: %+v", st)
	}
	if st.Origin == nil || st.Origin.Kind != "bundle" || !st.Origin.Writable {
		t.Fatalf("unexpected origin: %+v", st.Origin)
	}

	// 2. Check loads external release notes and combines multi-release markdown.
	checkRes, err := h.AppUpdateCheck(host.AppUpdateCheckRequest{Background: false})
	if err != nil {
		t.Fatalf("AppUpdateCheck: %v", err)
	}
	if !checkRes.Found || checkRes.Version != "2.1.0" || !checkRes.CanInstall || checkRes.Size != 42*1024*1024 {
		t.Fatalf("unexpected check result: %+v", checkRes)
	}
	if !strings.Contains(checkRes.Notes, "新增跨端能力矩阵与原生自动更新") || !strings.Contains(checkRes.Notes, "修复桌宠气泡定位") {
		t.Fatalf("combined notes missing entries: %q", checkRes.Notes)
	}

	if checkRes.CandidateID != c.id() {
		t.Fatal("candidate binding")
	}
	for _, id := range []string{"", "2.1.0", strings.Repeat("f", 64)} {
		if _, err := h.AppUpdateInstall(host.AppUpdateInstallRequest{CandidateID: id}, nil); err == nil || downloadCalled {
			t.Fatal("unbound install")
		}
	}
	// 3. Install with OnQuit stages package and schedules install-on-quit.
	var progressPts []int
	instRes, err := h.AppUpdateInstall(host.AppUpdateInstallRequest{CandidateID: checkRes.CandidateID, OnQuit: true}, func(p host.AppUpdateProgress) {
		progressPts = append(progressPts, p.Percent)
	})
	if err != nil {
		t.Fatalf("AppUpdateInstall(onQuit): %v", err)
	}
	if !instRes.OK || instRes.Mode != "onQuit" || !downloadCalled || !installOnQuitCalled || installCalled {
		t.Fatalf("unexpected onQuit install result: %+v dl=%v onQuit=%v inst=%v", instRes, downloadCalled, installOnQuitCalled, installCalled)
	}
	if len(progressPts) < 2 || progressPts[0] != 0 || progressPts[len(progressPts)-1] != 100 {
		t.Fatalf("unexpected progress points: %v", progressPts)
	}

	// 4. Immediate install from PhaseReady skips re-download and runs updaterInstall.
	downloadCalled = false
	instRes2, err := h.AppUpdateInstall(host.AppUpdateInstallRequest{CandidateID: checkRes.CandidateID, OnQuit: false}, nil)
	if err != nil {
		t.Fatalf("AppUpdateInstall(now): %v", err)
	}
	if !instRes2.OK || instRes2.Mode != "install" || downloadCalled || !installCalled {
		t.Fatalf("unexpected immediate install result: %+v dl=%v inst=%v", instRes2, downloadCalled, installCalled)
	}

	// 5. Auto-check / auto-download toggle & channel switch via Bridge dispatch.
	var sent [][]byte
	b := host.NewBridge(host.BridgeOptions{
		Host:               h,
		EnableReplayBuffer: true,
		Send: func(msg []byte) {
			sent = append(sent, append([]byte(nil), msg...))
		},
	})

	// Sticky appUpdate.status replays after bridge.ready.
	b.EmitEvent("appUpdate.status", st)
	if len(sent) != 0 {
		t.Fatalf("expected sticky event buffered before bridge.ready, got %d", len(sent))
	}
	b.HandleMessage("http://127.0.0.1:39200", `{"id":"r1","op":"bridge.ready","args":{}}`)
	foundStatusReplay := false
	for _, raw := range sent {
		if strings.Contains(string(raw), `"event":"appUpdate.status"`) {
			foundStatusReplay = true
		}
	}
	if !foundStatusReplay {
		t.Fatal("bridge.ready did not replay sticky appUpdate.status event")
	}

	reply, ok := b.HandleMessage("http://127.0.0.1:39200", `{"id":"r2","op":"appUpdate.setAuto","args":{"automaticChecks":false,"automaticDownloads":true}}`)
	if !ok {
		t.Fatal("appUpdate.setAuto rejected")
	}
	var resp struct {
		OK     bool                 `json:"ok"`
		Result host.AppUpdateStatus `json:"result"`
		Error  *host.ErrorBody      `json:"error"`
	}
	if err := json.Unmarshal(reply, &resp); err != nil || !resp.OK {
		t.Fatalf("appUpdate.setAuto failed: %s", string(reply))
	}
	if resp.Result.AutomaticChecks || !resp.Result.AutomaticDownloads {
		t.Fatalf("unexpected auto flags after setAuto: %+v", resp.Result)
	}

	// Invalid channel name must fail validation with invalid_args.
	badReply, _ := b.HandleMessage("http://127.0.0.1:39200", `{"id":"r3","op":"appUpdate.setChannel","args":{"channel":"bad channel!"}}`)
	var badResp host.Response
	_ = json.Unmarshal(badReply, &badResp)
	if badResp.OK || badResp.Error == nil || badResp.Error.Code != "invalid_args" {
		t.Fatalf("expected invalid_args for bad channel, got: %s", string(badReply))
	}

	// Valid channel switch succeeds and updates state.
	chReply, _ := b.HandleMessage("http://127.0.0.1:39200", `{"id":"r4","op":"appUpdate.setChannel","args":{"channel":"beta"}}`)
	var chResp struct {
		OK     bool                 `json:"ok"`
		Result host.AppUpdateStatus `json:"result"`
	}
	if err := json.Unmarshal(chReply, &chResp); err != nil || !chResp.OK || chResp.Result.Channel != "beta" {
		t.Fatalf("expected beta channel, got: %s", string(chReply))
	}

	// 6. Page-only update opens URL; Restart-only calls requestRestart.
	nextUpdate = updater.Update{
		App:     "Amadeus",
		Current: "2.0.0-alpha-5",
		Release: updater.Release{Version: "2.2.0", Build: "220", Channel: "beta", Page: "https://apps.apple.com/app/id123456"},
		Size:    0,
		Managed: updater.ManagedPage,
	}
	page := updateCandidate{Build: "220", Stream: "beta", Version: "2.2.0", Expires: time.Now().Add(time.Hour)}
	h.updates.candidates = []updateCandidate{page}
	if _, err := h.AppUpdateCheck(host.AppUpdateCheckRequest{}); err == nil || openedURL != "" {
		t.Fatal("non-Release page accepted")
	}
	nextUpdate.Page = releaseRoot + "tag/v2.2.0"
	pageCheck, err := h.AppUpdateCheck(host.AppUpdateCheckRequest{})
	if err != nil {
		t.Fatalf("page check: %v", err)
	}
	pageRes, err := h.AppUpdateInstall(host.AppUpdateInstallRequest{CandidateID: pageCheck.CandidateID}, nil)
	if err != nil || !pageRes.OK || pageRes.Mode != "page" || openedURL != releaseRoot+"tag/v2.2.0" {
		t.Fatalf("unexpected page install result: %+v url=%q err=%v", pageRes, openedURL, err)
	}

	nextUpdate = updater.Update{
		App:     "Amadeus",
		Current: "2.0.0-alpha-5",
		Restart: true,
		Managed: updater.ManagedSelf,
	}
	restartCheck, err := h.AppUpdateCheck(host.AppUpdateCheckRequest{})
	if err != nil {
		t.Fatalf("restart check: %v", err)
	}
	restartRes, err := h.AppUpdateInstall(host.AppUpdateInstallRequest{CandidateID: restartCheck.CandidateID}, nil)
	if err != nil || !restartRes.OK || restartRes.Mode != "restart" {
		t.Fatalf("unexpected restart result: %+v err=%v", restartRes, err)
	}
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	restarted := restartCalled
	mu.Unlock()
	if !restarted {
		t.Fatal("expected requestRestart to be invoked for Restart=true update")
	}
}

func TestScopeHostNativeUpdaterAndroidPermissionAndErrors(t *testing.T) {
	origOS := updaterTargetOS
	defer func() { updaterTargetOS = origOS }()
	updaterTargetOS = func() string { return "android" }

	settingsOpened := false
	h := newTestUpdaterScopeHost(t, scopeOps{
		updaterStatus: func() updater.State {
			return updater.State{
				Capability: updater.Capability{Managed: updater.ManagedSelf},
				Phase:      updater.PhaseIdle,
			}
		},
		updaterFind: func(background bool, done func(updater.Update)) {
			done(updater.Update{
				App:     "Amadeus",
				Current: "2.0.0-alpha-5",
				Release: updater.Release{Version: "2.1.0", Build: "210", Page: releaseRoot + "tag/v2.1.0"},
				Size:    50 * 1024 * 1024,
				Managed: updater.ManagedSelf,
			})
		},
		canInstallPackages: func(done func(bool)) {
			done(false)
		},
		openInstallSettings: func(done func(bool)) {
			settingsOpened = true
			done(true)
		},
	})

	h.updates.candidates = []updateCandidate{{Build: "210", Version: "2.1.0", Kind: "apk", Size: 50 << 20, Expires: time.Now().Add(time.Hour)}}
	androidCheck, err := h.AppUpdateCheck(host.AppUpdateCheckRequest{})
	if err != nil {
		t.Fatalf("android check: %v", err)
	}
	res, err := h.AppUpdateInstall(host.AppUpdateInstallRequest{CandidateID: androidCheck.CandidateID}, nil)
	if err != nil {
		t.Fatalf("android install permission gate returned error: %v", err)
	}
	if res.OK || res.Mode != "permission" || !res.NeedsPermission || !settingsOpened {
		t.Fatalf("expected permission prompt result, got: %+v settingsOpened=%v", res, settingsOpened)
	}

	// Find error propagates cleanly.
	errHost := newTestUpdaterScopeHost(t, scopeOps{
		updaterFind: func(background bool, done func(updater.Update)) {
			done(updater.Update{Err: errors.New("feed unreachable")})
		},
	})
	if _, err := errHost.AppUpdateCheck(host.AppUpdateCheckRequest{}); err == nil || !strings.Contains(err.Error(), "feed unreachable") {
		t.Fatalf("expected feed error, got %v", err)
	}
}
