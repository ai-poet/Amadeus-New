package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const androidXMLNamespace = "http://schemas.android.com/apk/res/android"

func readAndroidHostFile(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join("..", "..", "android-host", rel)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(raw)
}

// stripKotlinComments strips both `//` line comments and nested `/* ... */` block
// comments while preserving normal (`"..."`) and raw (`"""..."""`) string literals.
// Prevents N7 false-pass gaps where code inside block comments or split across lines
// bypassed naive line-prefix filtering.
func stripKotlinComments(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	n := len(src)
	i := 0
	for i < n {
		// Raw triple-quoted string literal: """..."""
		if i+2 < n && src[i] == '"' && src[i+1] == '"' && src[i+2] == '"' {
			out.WriteString(`"""`)
			i += 3
			for i < n {
				if i+2 < n && src[i] == '"' && src[i+1] == '"' && src[i+2] == '"' {
					out.WriteString(`"""`)
					i += 3
					break
				}
				out.WriteByte(src[i])
				i++
			}
			continue
		}
		// Standard double-quoted string literal: "..."
		if src[i] == '"' {
			out.WriteByte(src[i])
			i++
			for i < n {
				ch := src[i]
				out.WriteByte(ch)
				i++
				if ch == '\\' && i < n {
					out.WriteByte(src[i])
					i++
					continue
				}
				if ch == '"' {
					break
				}
			}
			continue
		}
		// Char literal: '...'
		if src[i] == '\'' {
			out.WriteByte(src[i])
			i++
			for i < n {
				ch := src[i]
				out.WriteByte(ch)
				i++
				if ch == '\\' && i < n {
					out.WriteByte(src[i])
					i++
					continue
				}
				if ch == '\'' {
					break
				}
			}
			continue
		}
		// Line comment: //...
		if i+1 < n && src[i] == '/' && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		// Nested block comment: /* ... */
		if i+1 < n && src[i] == '/' && src[i+1] == '*' {
			depth := 1
			i += 2
			for i < n && depth > 0 {
				if i+1 < n && src[i] == '/' && src[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if i+1 < n && src[i] == '*' && src[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				if src[i] == '\n' {
					out.WriteByte('\n')
				}
				i++
			}
			continue
		}
		out.WriteByte(src[i])
		i++
	}
	return out.String()
}

// validateAndroidManifestContract parses AndroidManifest.xml with strict XML
// namespace verification (requiring http://schemas.android.com/apk/res/android
// on every android:* attribute so tools:taskAffinity="" or un-namespaced attrs fail).
func validateAndroidManifestContract(raw string) error {
	dec := xml.NewDecoder(strings.NewReader(raw))
	foundScreenCap := false
	hasTaskAffinityAttr := false
	taskAffinityVal := ""
	excludeRecents := ""
	exported := ""
	noHistory := ""
	hasCoarseLocation := false
	hasQueries := false
	hasMiuiQuery := false
	hasLockedBoot := false

	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("AndroidManifest.xml XML parse error: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "activity":
			var name, aff, excl, exp, nh string
			var sawAff bool
			for _, a := range se.Attr {
				if a.Name.Space != androidXMLNamespace {
					continue
				}
				switch a.Name.Local {
				case "name":
					name = a.Value
				case "taskAffinity":
					sawAff = true
					aff = a.Value
				case "excludeFromRecents":
					excl = a.Value
				case "exported":
					exp = a.Value
				case "noHistory":
					nh = a.Value
				}
			}
			if name == ".ScreenCapturePermissionActivity" {
				foundScreenCap = true
				hasTaskAffinityAttr = sawAff
				taskAffinityVal = aff
				excludeRecents = excl
				exported = exp
				noHistory = nh
			}
		case "uses-permission":
			for _, a := range se.Attr {
				if a.Name.Space == androidXMLNamespace && a.Name.Local == "name" &&
					a.Value == "android.permission.ACCESS_COARSE_LOCATION" {
					hasCoarseLocation = true
				}
			}
		case "queries":
			hasQueries = true
		case "package":
			for _, a := range se.Attr {
				if a.Name.Space == androidXMLNamespace && a.Name.Local == "name" &&
					a.Value == "com.miui.securitycenter" {
					hasMiuiQuery = true
				}
			}
		case "action":
			for _, a := range se.Attr {
				if a.Name.Space == androidXMLNamespace && a.Name.Local == "name" &&
					strings.Contains(a.Value, "LOCKED_BOOT_COMPLETED") {
					hasLockedBoot = true
				}
			}
		}
	}

	if !foundScreenCap {
		return errors.New("AndroidManifest.xml missing .ScreenCapturePermissionActivity with android:name")
	}
	if !hasTaskAffinityAttr || taskAffinityVal != "" {
		return fmt.Errorf("C3: ScreenCapturePermissionActivity must declare android:taskAffinity=\"\" in android namespace (found=%v val=%q)", hasTaskAffinityAttr, taskAffinityVal)
	}
	if excludeRecents != "true" || exported != "false" {
		return fmt.Errorf("C3: ScreenCapturePermissionActivity attrs mismatch: android:excludeFromRecents=%q android:exported=%q", excludeRecents, exported)
	}
	if noHistory != "false" {
		return fmt.Errorf("C3: ScreenCapturePermissionActivity must keep android:noHistory=\"false\" (got %q)", noHistory)
	}
	if !hasCoarseLocation {
		return errors.New("M6: AndroidManifest.xml must declare android:name=\"android.permission.ACCESS_COARSE_LOCATION\"")
	}
	if !hasQueries || !hasMiuiQuery {
		return errors.New("M5: AndroidManifest.xml must declare <queries> with OEM packages (e.g. com.miui.securitycenter)")
	}
	if hasLockedBoot {
		return errors.New("L5: BootReceiver without directBootAware must not declare LOCKED_BOOT_COMPLETED")
	}
	return nil
}

func validateGradleAndKotlinPackageContract(gradleSrc string, kotlinFiles map[string]string) error {
	cleanGradle := stripKotlinComments(gradleSrc)
	if !strings.Contains(cleanGradle, `namespace = "dev.amadeus.host"`) {
		return errors.New("build.gradle.kts must declare namespace = \"dev.amadeus.host\"")
	}
	if !strings.Contains(cleanGradle, `applicationId = "com.amadeus.system"`) {
		return errors.New("build.gradle.kts must declare applicationId = \"com.amadeus.system\"")
	}
	if !strings.Contains(cleanGradle, "minSdk = 28") {
		return errors.New("C1: build.gradle.kts must set minSdk = 28")
	}
	if strings.Contains(cleanGradle, "minSdk = 26") {
		return errors.New("C1: stale minSdk = 26 still present in build.gradle.kts")
	}
	rePkg := regexp.MustCompile(`(?m)^\s*package\s+dev\.amadeus\.host\s*$`)
	for name, src := range kotlinFiles {
		clean := stripKotlinComments(src)
		if !rePkg.MatchString(clean) {
			return fmt.Errorf("%s missing expected 'package dev.amadeus.host' declaration", name)
		}
	}
	return nil
}

func validateMainActivityC11Contract(mainKtSrc string) error {
	clean := stripKotlinComments(mainKtSrc)
	if strings.Contains(clean, `"amadeusIncomingCall"`) {
		return errors.New("C11: MainActivity.kt must not double-dispatch incoming calls via nsgoView.send(\"amadeusIncomingCall\")")
	}
	return nil
}

func validateScreenProjectionC9Contract(projKtSrc string) error {
	clean := stripKotlinComments(projKtSrc)
	if strings.Contains(clean, "forceRedraw = false") {
		return errors.New("C9: ScreenProjectionService must not leave first capture with forceRedraw = false")
	}
	// Positive C9 assertion: ACTION_START_AND_CAPTURE explicitly calls scheduleCapture(..., forceRedraw = true).
	reFirstFrame := regexp.MustCompile(`scheduleCapture\([^)]*CAPTURE_SETTLE_DELAY_MS[^)]*forceRedraw\s*=\s*true\s*\)`)
	if !reFirstFrame.MatchString(clean) {
		return errors.New("C9: ScreenProjectionService ACTION_START_AND_CAPTURE must positively call scheduleCapture(..., settleDelayMs = CAPTURE_SETTLE_DELAY_MS, forceRedraw = true)")
	}
	listenIdx := strings.Index(clean, "reader.setOnImageAvailableListener(")
	redrawIdx := strings.Index(clean, "if (forceRedraw)")
	if listenIdx < 0 || redrawIdx < 0 || listenIdx > redrawIdx {
		return errors.New("C9: ScreenProjectionService must register OnImageAvailableListener BEFORE toggling vd.surface for forceRedraw")
	}
	return nil
}

func TestAndroidManifestXMLAndScreenCaptureTaskAffinity(t *testing.T) {
	raw := readAndroidHostFile(t, filepath.Join("app", "src", "main", "AndroidManifest.xml"))
	if err := validateAndroidManifestContract(raw); err != nil {
		t.Fatal(err)
	}

	// Verify ScreenCapturePermissionActivity uses finishAndRemoveTask and EXCLUDE_FROM_RECENTS.
	kt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "ScreenCapturePermissionActivity.kt")))
	if !strings.Contains(kt, "FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS") {
		t.Fatal("C3: ScreenCapturePermissionActivity.kt should include FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS")
	}
	if !strings.Contains(kt, "finishAndRemoveTask()") {
		t.Fatal("C3: ScreenCapturePermissionActivity.kt should call finishAndRemoveTask() to drop trampoline task cleanly")
	}
}

func TestAndroidHostKeyboardInsets(t *testing.T) {
	src := stripKotlinComments(readAndroidHostFile(t, "app/src/main/java/dev/amadeus/host/MainActivity.kt"))
	if !regexp.MustCompile(`configureNsgoWindow\(\)\s+nsgoView = amadeusApp.attachPrimaryView`).MatchString(src) {
		t.Fatal("configure the full window before attaching the primary NsgoView")
	}
	for _, needle := range []string{
		"WindowCompat.setDecorFitsSystemWindows(window, false)",
		"LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES",
		"SOFT_INPUT_ADJUST_RESIZE",
		"window.statusBarColor = Color.TRANSPARENT",
		"window.navigationBarColor = Color.TRANSPARENT",
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("missing NsgoActivity window contract %q", needle)
		}
	}
	if strings.Contains(src, "setOnApplyWindowInsetsListener") {
		t.Error("must not replace NsgoView's own IME inset listener")
	}
}

func TestAndroidAudioRecordReleaseBarrier(t *testing.T) {
	const dir = "app/src/main/java/dev/amadeus/host/"
	svc := stripKotlinComments(readAndroidHostFile(t, dir+"AudioBackgroundService.kt"))
	for _, part := range []string{
		"Executors.newSingleThreadExecutor", "old?.cancelled?.set(true)",
		"capturing.getAndSet(active)", "overlayControls?.recording(active)",
		"AudioRecord.READ_NON_BLOCKING", "check(read >= 0)",
		"AudioRecord.RECORDSTATE_RECORDING", "if (capture === session)",
		"runCatching { recorder?.stop() }", "runCatching { recorder?.release() }",
		"audioWorker.execute { main.post { reply.resolve(statusMap(context)) } }",
	} {
		if !strings.Contains(svc, part) {
			t.Errorf("missing AudioRecord lifetime contract %q", part)
		}
	}
	if strings.Count(svc, "AudioRecord(") != 1 ||
		!regexp.MustCompile(`(?s)private fun startCaptureLoop.*?audioWorker.execute.*?AudioRecord\(.*?recorder.startRecording\(\).*?setCapturing\(true\).*?finally.*?recorder\?\.release\(\).*?setCapturing\(false\).*?restoreStandby`).MatchString(svc) {
		t.Fatal("recording and release must stay on the single worker; failures must demote the FGS")
	}
	app := stripKotlinComments(readAndroidHostFile(t, dir+"AmadeusApp.kt"))
	for _, part := range []string{"startStandby(applicationContext, reply)", "activateCapture(reply)", "deactivateCapture(applicationContext, reply)", "deactivateCapture(applicationContext, reply, stop = true)"} {
		if !strings.Contains(app, "AudioBackgroundService."+part) {
			t.Errorf("bridge must wait for service completion: %s", part)
		}
	}
}

func TestAndroidHostMinSdk28AndKotlinContracts(t *testing.T) {
	// C1 + namespace/package invariants across Gradle and all Kotlin sources.
	gradle := readAndroidHostFile(t, filepath.Join("app", "build.gradle.kts"))
	ktDir := filepath.Join("..", "..", "android-host", "app", "src", "main", "java", "dev", "amadeus", "host")
	entries, err := os.ReadDir(ktDir)
	if err != nil {
		t.Fatalf("read ktDir: %v", err)
	}
	ktFiles := make(map[string]string, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".kt") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(ktDir, e.Name()))
		if rErr != nil {
			t.Fatalf("read %s: %v", e.Name(), rErr)
		}
		ktFiles[e.Name()] = string(raw)
	}
	if len(ktFiles) < 8 {
		t.Fatalf("expected >=8 Kotlin host files, found %d", len(ktFiles))
	}
	if err := validateGradleAndKotlinPackageContract(gradle, ktFiles); err != nil {
		t.Fatal(err)
	}

	// C6 + C11 + C13 + N3 + N4: MainActivity contracts (evaluated on comment-stripped code).
	mainKt := stripKotlinComments(ktFiles["MainActivity.kt"])
	if !strings.Contains(mainKt, "override fun onRequestPermissionsResult") || !strings.Contains(mainKt, "nsgoView.permissionResult(") {
		t.Fatal("C13: MainActivity.kt must forward onRequestPermissionsResult to nsgoView.permissionResult")
	}
	if !strings.Contains(mainKt, "override fun setPictureInPictureParams") || !strings.Contains(mainKt, "override fun onWindowFocusChanged") {
		t.Fatal("C6: MainActivity.kt must guard setPictureInPictureParams and onWindowFocusChanged against NSGo VideoPictureInPicture overwrite")
	}
	if err := validateMainActivityC11Contract(ktFiles["MainActivity.kt"]); err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{
		"EXTRA_INTENT_CONSUMED",
		"FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY",
		"override fun onSaveInstanceState(",
		"markIntentConsumed(",
		"callPipParamsApplied",
	} {
		if !strings.Contains(mainKt, needle) {
			t.Fatalf("N3/N4: MainActivity.kt missing %q", needle)
		}
	}

	// C7 + N1 + N2 + N6: UsageStatsWatcher, ScreenCaptureManager, ScreenCaptureBlacklist contracts.
	usageKt := stripKotlinComments(ktFiles["UsageStatsWatcher.kt"])
	for _, needle := range []string{
		"if (!hasUsageStatsPermission(appContext)",
		"isScreenInteractiveAndUnlocked",
		"DEFAULT_CACHE_MAX_AGE_MS",
		"lastObservedForegroundAtMs",
		"totalTimeInForeground",
		"resolveMostCredible(",
	} {
		if !strings.Contains(usageKt, needle) {
			t.Fatalf("C7/N2: UsageStatsWatcher.kt missing %q", needle)
		}
	}
	// N2: L1_LOOKBACK_WINDOWS_MS must NOT include a stale 24h window.
	l1WinRe := regexp.MustCompile(`L1_LOOKBACK_WINDOWS_MS\s*=\s*longArrayOf\([^)]*\)`)
	l1WinDecl := l1WinRe.FindString(usageKt)
	if l1WinDecl == "" || strings.Contains(l1WinDecl, "24 * 60") {
		t.Fatalf("N2: L1_LOOKBACK_WINDOWS_MS must omit stale 24h lookback, got %q", l1WinDecl)
	}

	mgrKt := stripKotlinComments(ktFiles["ScreenCaptureManager.kt"])
	for _, needle := range []string{
		"probeExecutor.execute",
		"verifyLiveForegroundForCapture()",
		"ScreenCapturePrivacyGuard.evaluateLiveForeground(",
		"liveForegroundPkgProvider",
	} {
		if !strings.Contains(mgrKt, needle) {
			t.Fatalf("N1/N6: ScreenCaptureManager.kt missing %q", needle)
		}
	}
	if strings.Contains(mgrKt, "pendingForegroundPkg") {
		t.Fatal("N1: stale pendingForegroundPkg field must not exist in ScreenCaptureManager.kt")
	}

	// C9 + N1 + N5 + L8: ScreenProjectionService contracts.
	projKtRaw := ktFiles["ScreenProjectionService.kt"]
	if err := validateScreenProjectionC9Contract(projKtRaw); err != nil {
		t.Fatal(err)
	}
	projKt := stripKotlinComments(projKtRaw)
	if !strings.Contains(projKt, "catch (t: Throwable)") {
		t.Fatal("L8: ScreenProjectionService worker must catch Throwable around processImageAndRespond")
	}
	// N1: ScreenProjectionService verifies live foreground BEFORE reading/encoding pixels.
	if strings.Count(projKt, "ScreenCaptureManager.verifyLiveForegroundForCapture()") < 2 {
		t.Fatal("N1: ScreenProjectionService must call verifyLiveForegroundForCapture() before frame capture AND before pixel decode/encode")
	}
	if !strings.Contains(projKt, "verifiedLivePackage = liveCheck.packageName") {
		t.Fatal("N1: ScreenProjectionService must forward live capture-time package into deliverCaptureSuccess")
	}
	// N5: Recomputes live display metrics on reuse & redraw retry.
	if !strings.Contains(projKt, "computeCaptureMetrics(") || strings.Count(projKt, "ensureVirtualDisplaySize(") < 3 {
		t.Fatal("N5: ScreenProjectionService must recompute live display dimensions via ensureVirtualDisplaySize on reuse and redraw retry")
	}

	// N8: ScreenCaptureBlacklist tiered luminance + spread check aligned with Go.
	blKt := stripKotlinComments(ktFiles["ScreenCaptureBlacklist.kt"])
	for _, needle := range []string{
		"object ScreenCapturePrivacyGuard",
		"nearZeroCount",
		"visibleCount",
		"sumLuma",
		"tier1PureBlack",
		"tier2FlatBlack",
	} {
		if !strings.Contains(blKt, needle) {
			t.Fatalf("N1/N8: ScreenCaptureBlacklist.kt missing %q", needle)
		}
	}
}

func TestAndroidHostStaticReviewContractsAndBridgeOpCounts(t *testing.T) {
	// Validate ALL XML files under android-host/app/src/main are well-formed XML.
	xmlRoot := filepath.Join("..", "..", "android-host", "app", "src", "main")
	xmlCount := 0
	if err := filepath.WalkDir(xmlRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".xml") {
			return err
		}
		xmlCount++
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		dec := xml.NewDecoder(strings.NewReader(string(raw)))
		for {
			_, tokErr := dec.Token()
			if tokErr != nil {
				if errors.Is(tokErr, io.EOF) {
					break
				}
				t.Fatalf("XML parse error in %s: %v", p, tokErr)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("walk xmlRoot: %v", err)
	}
	if xmlCount < 4 {
		t.Fatalf("expected >=4 XML files under android-host/app/src/main, found %d", xmlCount)
	}

	// H2 + L4: AudioBackgroundService catches SecurityException and promotes before capturing=true.
	audioKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "AudioBackgroundService.kt")))
	if !strings.Contains(audioKt, "catch (e: SecurityException)") {
		t.Fatal("H2: AudioBackgroundService must catch SecurityException in promoteForeground")
	}
	promIdx := strings.Index(audioKt, "if (promoteForeground(withMic = true))")
	capIdx := strings.Index(audioKt, "setCapturing(true)")
	if promIdx < 0 || capIdx < 0 || capIdx < promIdx {
		t.Fatal("H2: AudioBackgroundService must call setCapturing(true) only AFTER promoteForeground(withMic = true) succeeds")
	}

	// H3 + M9: MainActivity forwards onBackPressed -> nsgoView.back() and guards PiP foreground state.
	mainKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "MainActivity.kt")))
	if !strings.Contains(mainKt, "override fun onBackPressed()") || !strings.Contains(mainKt, "nsgoView.back()") {
		t.Fatal("H3: MainActivity must override onBackPressed() and forward to nsgoView.back()")
	}
	if !strings.Contains(mainKt, "!isInPictureInPictureMode") {
		t.Fatal("M9: MainActivity must factor !isInPictureInPictureMode into onActivityForegroundChanged")
	}

	// H4: ScreenCaptureManager timeout cleanup.
	mgrKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "ScreenCaptureManager.kt")))
	if !strings.Contains(mgrKt, "PENDING_CAPTURE_TIMEOUT_MS") || !strings.Contains(mgrKt, "armPendingTimeoutLocked()") {
		t.Fatal("H4: ScreenCaptureManager must arm a local timeout to unstick pendingCallback")
	}

	// H5 + M3 + M4 + L11 + C11: IncomingCallActivity singleTop onNewIntent, answered=1,
	// answered idempotency guard, cancel/error do not launch, and source-aware ringtone/alarm sound.
	callKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "IncomingCallActivity.kt")))
	for _, needle := range []string{
		"override fun onNewIntent(",
		`appendQueryParameter("answered", "1")`,
		"EXTRA_CALL_DISPATCH_ID",
		"if (answered) return",
		"AudioAttributes.USAGE_ALARM",
		"AudioAttributes.USAGE_NOTIFICATION_RINGTONE",
	} {
		if !strings.Contains(callKt, needle) {
			t.Fatalf("H5/M4/C11/L11: IncomingCallActivity.kt missing %q", needle)
		}
	}
	if strings.Contains(callKt, "onDismissCancelled() = launch()") || strings.Contains(callKt, "onDismissError() = launch()") {
		t.Fatal("M3: IncomingCallActivity must not call launch() on keyguard cancel/error")
	}

	// M4 + L1: AlarmReceiver distinct actions, isolated notificationIdFor, no autoCancel+ongoing mix.
	alarmKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "AlarmReceiver.kt")))
	if !strings.Contains(alarmKt, "ACTION_PROACTIVE_CALL") || !strings.Contains(alarmKt, "ACTION_USER_ALARM") || !strings.Contains(alarmKt, "fun notificationIdFor(") {
		t.Fatal("M4/L1: AlarmReceiver must isolate PendingIntent actions and notification IDs")
	}
	if strings.Contains(alarmKt, ".setAutoCancel(true)") {
		t.Fatal("M4: ongoing incoming-call notification must not mix setAutoCancel(true)")
	}

	// M5 + L3: OemSettingsHelper explicit ComponentName bypasses canResolve, openAppDetails returns Boolean.
	oemKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "OemSettingsHelper.kt")))
	if !strings.Contains(oemKt, "intent.component == null && !canResolve(") || !strings.Contains(oemKt, "private fun openAppDetails(context: Context): Boolean") {
		t.Fatal("M5: OemSettingsHelper must allow explicit ComponentName starts and return real openAppDetails status")
	}

	// Item 2 + M1 + M2 + L2 + L6: UsageStatsWatcher multi-tier lookback + UsageStats fallback + KeyguardManager.
	usageKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "UsageStatsWatcher.kt")))
	for _, needle := range []string{
		"object ForegroundPackageResolver",
		"fun queryForegroundPackageFromUsageStats(",
		"KeyguardManager",
		"isKeyguardLocked",
		"L0_LOOKBACK_WINDOWS_MS",
		"triggeredThresholdsMinutes",
		"KEY_ENABLED",
	} {
		if !strings.Contains(usageKt, needle) {
			t.Fatalf("Item2/M1/M2/L2/L6: UsageStatsWatcher.kt missing %q", needle)
		}
	}

	// M10 + N1: AmadeusApp deferred surface-0 detach grace window, liveForegroundPackageProvider,
	// and the exact set of Kotlin host methods.
	appKt := stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "AmadeusApp.kt")))
	if !strings.Contains(appKt, "SURFACE_DETACH_GRACE_MS") || !strings.Contains(appKt, "scheduleDeferredDetachIfIdle()") {
		t.Fatal("M10: AmadeusApp must defer surface-0 detach across async overlay.state races")
	}
	if !strings.Contains(appKt, "liveForegroundPackageProvider = { watcher.currentForegroundPackage(allowCachedFallback = false) }") {
		t.Fatal("N1/N2: AmadeusApp must pass strict no-cache liveForegroundPackageProvider to ScreenCaptureManager")
	}

	// Keep the public WebView registry separate from private host operations.
	if got := len(host.SupportedBridgeOps()); got != 79 {
		t.Fatalf("WebView SupportedBridgeOps count = %d, want 79 (75 baseline + 3 media + quote.sync)", got)
	}
	if !strings.Contains(appKt, `view.handle("bridge.control/v2")`) || !strings.Contains(appKt, `"bridgeV2" to true`) {
		t.Fatal("missing envelope advertisement or control handler")
	}
	for _, part := range []string{
		`view.handle("amadeus.ping")`, `view.handle("amadeus.bridge/v2")`, "routes.dispatch(data, reply)",
		`"hostProtocol" to listOf(1, 2)`, `"hostInstance" to HostBridge.instance`, `"handlers" to routes.handlers()`,
		"HostBridge(envelope) { name, handler -> view.handle(name, handler) }",
		"overlayControls.bind(view, routes)", "PublicEntry.bind(routes)",
	} {
		if !strings.Contains(appKt, part) {
			t.Fatalf("missing embedded bridge binding %q", part)
		}
	}
	const dir = "app/src/main/java/dev/amadeus/host/"
	source := func(name string) string { return stripKotlinComments(readAndroidHostFile(t, dir+name+".kt")) }
	bridge := source("HostBridge")
	for _, part := range []string{`"version" to 1`, `"cancellable" to false`, "registerV1(name, handler)",
		"routes[name] = Route(", "route.handler.call(payload, callback)", "sent.compareAndSet(false, true)"} {
		if !strings.Contains(bridge, part) {
			t.Fatalf("missing dual host registration or dispatch %q", part)
		}
	}
	all := appKt + source("OverlayControls") + source("PublicEntry")
	expected := strings.Fields(`
		permissions.probe/v1 permissions.request/v1 permissions.cancel/v1 permissions.openSettings/v1
		device.summary/v1 host.bringToFront public.open/v1
		overlay.state overlay.permission overlay.openSettings overlay.closed overlay.opening overlay.mode
		overlay.failure overlay.voice overlay.captureCheck usageStats.status usageStats.configure usageStats.openSettings
		screen.capture screen.status screen.stopSession widget.canPin widget.pin pip.status pip.setState quote.sync
		alarm.sync alarm.capabilities alarm.openExactSettings alarm.openFullScreenSettings
		call.scheduleProactive call.cancelProactive call.triggerIncoming
		audioBg.startBackground audioBg.stopBackground audioBg.activateCapture audioBg.deactivateCapture
		audioBg.getStatus audioBg.wasServiceKilled audioBg.isBatteryOptimizationExempt audioBg.getOemProfile
		audioBg.requestBatteryExemption audioBg.openManufacturerBattery audioBg.openPopupSettings`)
	if strings.Count(all, `view.handle("`) != 3 || strings.Count(all, `routes.handle("`) != len(expected) {
		t.Fatal("unexpected bootstrap or business handler count")
	}
	for _, method := range expected {
		if strings.Count(all, `routes.handle("`+method+`"`) != 1 {
			t.Errorf("expected one shared Android handler for %s", method)
		}
	}
}

// TestAndroidHostContractNegativeMutationsMustFail verifies N7: intentionally broken
// manifest namespaces, Gradle/Kotlin packages, block-commented vs live double-dispatch,
// and broken C9 forceRedraw ordering MUST fail the contract validators.
func TestAndroidHostContractNegativeMutationsMustFail(t *testing.T) {
	realManifest := readAndroidHostFile(t, filepath.Join("app", "src", "main", "AndroidManifest.xml"))
	realGradle := readAndroidHostFile(t, filepath.Join("app", "build.gradle.kts"))
	realProj := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "ScreenProjectionService.kt"))
	realMain := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "MainActivity.kt"))

	// 1. Wrong XML namespace (tools:taskAffinity="" instead of android:taskAffinity="") MUST fail.
	wrongNS := strings.Replace(realManifest, `android:taskAffinity=""`, `tools:taskAffinity=""`, 2)
	if err := validateAndroidManifestContract(wrongNS); err == nil {
		t.Fatal("N7: tools:taskAffinity=\"\" falsely passed manifest contract")
	}

	// 2. Removing android:taskAffinity="" on ScreenCapturePermissionActivity MUST fail.
	missingAff := strings.ReplaceAll(realManifest, `android:taskAffinity=""`, "")
	if err := validateAndroidManifestContract(missingAff); err == nil {
		t.Fatal("N7: missing android:taskAffinity=\"\" falsely passed manifest contract")
	}

	// 3. Wrong Gradle namespace or wrong Kotlin package MUST fail.
	wrongGradleNS := strings.Replace(realGradle, `namespace = "dev.amadeus.host"`, `namespace = "dev.wrong.host"`, 1)
	if err := validateGradleAndKotlinPackageContract(wrongGradleNS, map[string]string{"MainActivity.kt": realMain}); err == nil {
		t.Fatal("N7: mismatched Gradle namespace falsely passed contract")
	}
	wrongKtPkg := strings.Replace(realMain, "package dev.amadeus.host", "package dev.wrong.host", 1)
	if err := validateGradleAndKotlinPackageContract(realGradle, map[string]string{"MainActivity.kt": wrongKtPkg}); err == nil {
		t.Fatal("N7: mismatched Kotlin package falsely passed contract")
	}

	// 4. C11 block comment handling: block-commented mention passes, live call fails.
	blockCommented := realMain + "\n/* legacy: nsgoView.send(\"amadeusIncomingCall\", mapOf()) */\n"
	if err := validateMainActivityC11Contract(blockCommented); err != nil {
		t.Fatalf("N7: block-commented amadeusIncomingCall should be ignored, got %v", err)
	}
	liveDoubleDispatch := realMain + "\nfun broken() { nsgoView.send(\"amadeusIncomingCall\", emptyMap<String, Any>()) }\n"
	if err := validateMainActivityC11Contract(liveDoubleDispatch); err == nil {
		t.Fatal("N7: live amadeusIncomingCall dispatch falsely passed C11 contract")
	}

	// 5. C9 positive assertion: changing first-frame forceRedraw=true -> false OR omitting it MUST fail.
	brokenForceFalse := strings.Replace(realProj, "settleDelayMs = CAPTURE_SETTLE_DELAY_MS, forceRedraw = true", "settleDelayMs = CAPTURE_SETTLE_DELAY_MS, forceRedraw = false", 1)
	if err := validateScreenProjectionC9Contract(brokenForceFalse); err == nil {
		t.Fatal("N7: forceRedraw = false falsely passed C9 contract")
	}
	omittedForceTrue := strings.Replace(realProj, "settleDelayMs = CAPTURE_SETTLE_DELAY_MS, forceRedraw = true", "settleDelayMs = CAPTURE_SETTLE_DELAY_MS", 1)
	if err := validateScreenProjectionC9Contract(omittedForceTrue); err == nil {
		t.Fatal("N7: missing positive forceRedraw = true falsely passed C9 contract")
	}
	// 6. C9 ordering: placing if (forceRedraw) before reader.setOnImageAvailableListener MUST fail.
	swappedOrder := "scheduleCapture(maxWidth, quality, keepSession, ttlSec, settleDelayMs = CAPTURE_SETTLE_DELAY_MS, forceRedraw = true)\n" +
		"if (forceRedraw) { vd.surface = null }\nreader.setOnImageAvailableListener(imageListener, h)\n"
	if err := validateScreenProjectionC9Contract(swappedOrder); err == nil {
		t.Fatal("N7: inverted forceRedraw/listener order falsely passed C9 contract")
	}
}

// locateNsgoModuleSource finds the pinned NSGo module sources (read-only
// reference) so overlay window flags can be checked statically. Returns "" when
// the module cache is not available on this machine.
func locateNsgoModuleSource(t *testing.T, rel string) string {
	t.Helper()
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/nsgo-dev/nsgo").Output()
	if err == nil {
		if raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), rel)); err == nil {
			return string(raw)
		}
	}
	return ""
}

// The red phone overlay must remain touchable (not passive) and use the NSGo
// overlay window contract that keeps it touchable while non-focusable and
// focusable when the interactive panel (with IME input) is open.
func TestMobileOverlayTouchAndWindowFlagContract(t *testing.T) {
	overlayGo, err := os.ReadFile("mobile_pet_overlay.go")
	if err != nil {
		t.Fatalf("read mobile_pet_overlay.go: %v", err)
	}
	overlayUI, err := os.ReadFile("mobile_pet_overlay_ui.go")
	if err != nil {
		t.Fatalf("read mobile_pet_overlay_ui.go: %v", err)
	}
	src := string(overlayGo)
	ui := string(overlayUI)
	for _, want := range []string{
		`c.desired == "panel" || c.desired == "menu"`,
		`c.desired == "passive"`,
		"env.OverlayHidden()",
		"mobileOverlayStylePhone",
		"c.tryOpen(epoch, remaining-1)",
		"mobileTapMultiClickCount",
		"mobileTapMultiClickWindow",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("mobile_pet_overlay.go missing overlay interaction contract %q", want)
		}
	}
	// Phone frame is the only overlay style: no frameless rendering or style switch UI.
	for _, banned := range []string{
		"mobileOverlayStyleFrameless",
		"mobile-pet-frameless",
		"mobile-pet-menu-style",
		"mobile-pet-panel-style",
		"切无框立绘",
		"切红手机框",
	} {
		if strings.Contains(src, banned) || strings.Contains(ui, banned) {
			t.Fatalf("overlay must not keep removed frameless/style-switch entry %q", banned)
		}
	}
	// Phone and More + home-style panel layout.
	for _, want := range []string{
		`"mobile-pet-phone"`,
		`"mobile-pet-menu-btn"`,
		`"mobile-pet-panel-more"`,
		`"mobile-pet-panel-header"`,
		`"mobile-pet-panel-sprite"`,
		`"mobile-pet-panel-messages"`,
		`"mobile-pet-panel-input"`,
		`"mobile-pet-panel-send"`,
		`"mobile-pet-panel-realtime"`,
		`"mobile-pet-panel-look"`,
	} {
		if !strings.Contains(ui, want) {
			t.Fatalf("mobile_pet_overlay_ui.go missing interactive overlay TestID %s", want)
		}
	}

	// NSGo's Android overlay window: touchable unless passive, focusable only
	// when requested (panel/IME), never FLAG_NOT_TOUCHABLE on the default path.
	overlaysJava := locateNsgoModuleSource(t, "internal/platform/android/java/dev/oneo/nsgo/Overlays.java")
	if overlaysJava == "" {
		t.Skip("nsgo module cache not available; static Android overlay flag check skipped")
	}
	for _, want := range []string{
		"FLAG_NOT_TOUCH_MODAL",
		"if (!focusable) f |= WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE",
		"if (passive) f |= WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE",
		"boolean focusable = Protocol.flag(flags, 3) && !passive",
	} {
		if !strings.Contains(overlaysJava, want) {
			t.Fatalf("NSGo Overlays.java missing expected touch/focus window contract: %q", want)
		}
	}
	if strings.Contains(overlaysJava, "FLAG_NOT_TOUCHABLE") && !strings.Contains(overlaysJava, "if (passive) f |= WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE") {
		t.Fatal("NSGo overlay flags must only apply FLAG_NOT_TOUCHABLE for passive overlays")
	}
}

// Edge-to-edge activity + WebView must not leave a black band between the
// transparent status bar and the page: MainActivity keeps edge-to-edge and
// transparent bars, newRoot no longer pads the WebView top by the status bar,
// and the top inset is handed to CSS (--am-safe-top) consumed by tokens.css.
// Keyboard resize (ADJUST_RESIZE + bottom-only padding) must stay intact.
func TestAndroidTopBlankAndSafeAreaContract(t *testing.T) {
	mainKt := readAndroidHostFile(t, "app/src/main/java/dev/amadeus/host/MainActivity.kt")
	for _, want := range []string{
		"WindowCompat.setDecorFitsSystemWindows(window, false)",
		"window.statusBarColor = Color.TRANSPARENT",
		"window.navigationBarColor = Color.TRANSPARENT",
		"SOFT_INPUT_ADJUST_RESIZE",
	} {
		if !strings.Contains(mainKt, want) {
			t.Fatalf("MainActivity.kt lost edge-to-edge/keyboard contract: %q", want)
		}
	}
	wv, err := os.ReadFile("webview.go")
	if err != nil {
		t.Fatalf("read webview.go: %v", err)
	}
	wvSrc := string(wv)
	for _, want := range []string{
		"style.Padding = core.Edges{Bottom: max(0, insets.Bottom-cx.Env().KeyboardHeight())}",
		"--am-safe-top",
		"cx.Env().SafeArea().Top",
		"root.Style.PaddingEnv.Bottom = core.EnvKeyboard",
	} {
		if !strings.Contains(wvSrc, want) {
			t.Fatalf("webview.go missing Android safe-area/top-blank contract: %q", want)
		}
	}
	if strings.Contains(wvSrc, "style.Padding = core.Insets(cx)") {
		t.Fatal("webview.go must not pad the Android WebView with the full system insets (causes top black band)")
	}
	cssRaw, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "app", "styles", "tokens.css"))
	if err != nil {
		t.Fatalf("read tokens.css: %v", err)
	}
	css := string(cssRaw)
	if !strings.Contains(css, "padding-top: max(env(safe-area-inset-top, 0px), var(--am-safe-top, 0px));") {
		t.Fatal("tokens.css must consume --am-safe-top for body top padding")
	}
}

func TestAndroidOverlayRecoveryAndCaptureContract(t *testing.T) {
	const dir = "app/src/main/java/dev/amadeus/host/"
	controls := stripKotlinComments(readAndroidHostFile(t, dir+"OverlayControls.kt"))
	for _, part := range []string{
		"OverlayService.customize", "PendingIntent.FLAG_IMMUTABLE", "UUID.randomUUID()", "if (id != actions[action]) return false",
		"actions.remove(action)", "恢复交互", "关闭", "areNotificationsEnabled()", "NotificationManager.IMPORTANCE_NONE",
		"if (!voiceClicked || !visible()) return", "!visible() -> \"blocked\"", "app.checkSelfPermission(Manifest.permission.RECORD_AUDIO)",
		"ScreenCaptureManager.verifyLiveForegroundForCapture()", "worker.execute", "routes.handle(\"overlay.captureCheck\")",
	} {
		if !strings.Contains(controls, part) {
			t.Errorf("overlay controls missing %q", part)
		}
	}
	for _, part := range []string{"check?.packageName", "check?.label", "AudioBackgroundService.activateCapture", "AudioBackgroundService.startStandby"} {
		if strings.Contains(controls, part) {
			t.Errorf("overlay controls must not expose capture metadata or start audio: %s", part)
		}
	}
}

func TestPermissionProbeAndLeaseIsolation(t *testing.T) {
	read := func(name string) string {
		return stripKotlinComments(readAndroidHostFile(t, "app/src/main/java/dev/amadeus/host/"+name+".kt"))
	}
	probe := read("permissions/PermissionProbe")
	queue := read("permissions/SystemRequestQueue")
	summary := read("permissions/DeviceSummary")
	watcher := read("UsageStatsWatcher")
	if strings.Contains(probe, "requestPermissions(") || strings.Contains(probe, "startActivity(") ||
		!strings.Contains(probe, `"notification.listen", "accessibility", "shizuku" -> unsupported()`) {
		t.Fatal("passive snapshot must not request access or expose experimental drivers")
	}
	for _, guard := range []string{"visible() ?: return", "active != null", "Reason.NO_TURN", "Reason.TIMEOUT", "fun cancel(", "seen.add(identity)"} {
		if !strings.Contains(queue, guard) {
			t.Fatalf("missing queue guard %s", guard)
		}
	}
	if strings.Contains(watcher, "getBoolean(KEY_ENABLED") || !strings.Contains(watcher, "elapsedRealtime() < leaseDeadline") {
		t.Fatal("usage watcher must not restart without a live lease")
	}
	for _, key := range []string{"Build.MODEL", "Build.SERIAL", "ANDROID_ID", "queryEvents", "requestPermissions", "getInstalledPackages"} {
		if strings.Contains(summary, key) {
			t.Fatalf("summary reads forbidden field %s", key)
		}
	}
}

func TestAndroidHostScreenEpochAndReleaseContract(t *testing.T) {
	read := func(name string) string {
		return stripKotlinComments(readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", name+".kt")))
	}
	ordered := func(name, source string, parts ...string) {
		t.Helper()
		for _, part := range parts {
			i := strings.Index(source, part)
			if i < 0 {
				t.Fatalf("%s: missing/out of order %q", name, part)
			}
			source = source[i+len(part):]
		}
	}
	mgr, activity, svc, app := read("ScreenCaptureManager"), read("ScreenCapturePermissionActivity"), read("ScreenProjectionService"), read("AmadeusApp")
	ordered("consent owner", activity,
		"EXTRA_GENERATION, generation",
		"savedInstanceState != null",
		"registerConsentActivity(this, generation)",
		"!deliveredResult && requestCode",
		"onConsentResult(this, generation, resultCode")
	ordered("pending generation", mgr,
		"UUID.randomUUID()",
		"it.generation == generation",
		"SystemClock.elapsedRealtime() < it.started + PENDING_CAPTURE_TIMEOUT_MS",
		"claimServiceIntent",
		"if (p.dispatched) return null",
		"p.dispatched = true",
		"armPendingTimeoutLocked()",
		"p.request.epoch, p.generation",
		"request.epoch <= stoppedThrough",
		"currentLocked(p.generation) !== p",
		"p.targetPackage = preCheck.packageName")
	ordered("once", mgr,
		"fun onConsentResult(",
		"currentLocked(generation) ?: return",
		"p.consentUsed || p.activity?.get() !== activity",
		"p.consentUsed = true",
		"ContextCompat.startForegroundService")
	ordered("delivery", mgr,
		"fun deliverCaptureSuccess(",
		"verifyLiveForegroundForCapture()",
		"liveCheck.packageName != servicePkg",
		"currentLocked(generation) ?: return false",
		"p.targetPackage != servicePkg",
		"SystemClock.elapsedRealtime() >= deadline",
		"clearPendingLocked()",
		`"epoch" to p.request.epoch`,
		`"imageBase64" to imageBase64`)
	ordered("release", mgr,
		"@Synchronized",
		"fun stopSession(",
		"pending?.generation != timeoutGeneration",
		"expectedEpoch < epoch",
		"stale = clearPendingLocked()",
		"finishFromTimeout()",
		"ScreenProjectionService.requestStop(context)",
		"completed && !ScreenProjectionService.isSessionActive()",
		`"released" to released`,
		`"reason" to`)
	ordered("revocation", app, "Intent.ACTION_SCREEN_OFF", "fun stopScreenCapture(", "ScreenCaptureManager.stopSession(applicationContext)",
		"fun usageRevoked()",
		"ScreenCaptureManager.stopSession(applicationContext)",
		`stopScreenCapture("background")`,
		`stopScreenCapture("overlay_closed")`)
	ordered("bridge", app,
		`view.send("screen.sessionEnded", receipt)`,
		`routes.handle("screen.capture",`,
		`m?.get("epoch")`,
		`routes.handle("screen.stopSession",`,
		`get("epoch")`,
		"ScreenCaptureManager.stopSession(applicationContext, epoch)")
	ordered("deadline", svc,
		"MAX_TASK_MS = 90_000L",
		"MAX_CAPTURE_MS = 45_000L",
		"claimServiceIntent(token)",
		"captureInFlight.compareAndSet(false, true)",
		"taskDeadline = pending.started + MAX_TASK_MS",
		"captureDeadline = minOf(sessionDeadline, pending.started + MAX_CAPTURE_MS)",
		"SystemClock.elapsedRealtime() < captureDeadline",
		"armSessionTtl(ttlSec: Int)",
		"SystemClock.elapsedRealtime()",
		"minOf(taskDeadline, now + ttlSec * 1000L)",
		"postDelayed(r, remaining)")
	if len(regexp.MustCompile(`taskDeadline\s*=([^=])`).FindAllString(svc, -1)) != 2 || strings.Contains(svc, "System.currentTimeMillis() + ttlSec") {
		t.Fatal("hard deadline may be renewed or based on wall time")
	}
	ordered("teardown", svc,
		"@Synchronized\n    private fun teardownAndStop",
		"if (released) return true",
		"terminating = true",
		"ScreenCaptureManager.onTeardown(epoch)",
		"removeCallbacksAndMessages(null)",
		"virtualDisplay?.release()",
		"imageReader?.close()",
		"mp.stop()",
		"stopForeground(STOP_FOREGROUND_REMOVE)",
		"return false",
		"stopSelf()",
		"released = true",
		"ScreenCaptureManager.onSessionEnded(epoch, reason, released)")
}

func TestAndroidOverlayOEMRecoveryContract(t *testing.T) {
	read := func(name string) string {
		return stripKotlinComments(readAndroidHostFile(t, "app/src/main/java/dev/amadeus/host/"+name+".kt"))
	}
	require := func(name string, parts ...string) {
		t.Helper()
		src := read(name)
		for _, part := range parts {
			if !strings.Contains(src, part) {
				t.Errorf("%s missing %q", name, part)
			}
		}
	}
	for _, name := range []string{"OemSettingsHelper", "permissions/RecoveryManager", "OverlayRecovery"} {
		src := read(name)
		for _, forbidden := range []string{"startActivity(", "SettingsRouter.open(", "startForegroundService(", "startService(", "requestPermissions("} {
			if strings.Contains(src, forbidden) {
				t.Errorf("%s performs %s", name, forbidden)
			}
		}
	}
	require("OverlayControls", "notifications.activeNotifications", "Manifest.permission.POST_NOTIFICATIONS",
		"action.actionIntent == restoreIntent", "Notification.FLAG_FOREGROUND_SERVICE", "getNotificationChannelGroup",
		"if (visible()) checkPassive()", "main.removeCallbacks(timeout)", "recovery.remaining(SystemClock.elapsedRealtime())",
		`!deliverable() -> control("unreachable")`, `remaining == 0L -> control("timeout")`,
		`putExtra("overlayEpoch", recovery.epoch)`, `intent.getLongExtra("overlayEpoch", -1L) != recovery.epoch`,
		"PendingIntent.FLAG_CANCEL_CURRENT", "recovery.epoch.toString()", "recovery.opening(epochOf(data))",
		"recovery.helpClicked(epoch, reason) { SettingsRouter.open(activity, it) }",
		`getSharedPreferences("overlay_help"`, "prefs.edit().putLong", "立即恢复", "30 秒", `control("retry")`)
	require("permissions/PermissionProbe", `"oem.autostart", "oem.backgroundActivity" ->`, "SystemStatus.DEGRADED, Route.MANUAL")
	require("permissions/SettingsRouter", "OemSettingsHelper.candidates(activity, key)", "Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS", "nsgo.overlay")
	require("MainActivity", "overlayControls.foreground(true)", "overlayControls.consume(intent)", "overlayControls.interruptGesture()", "设置帮助", "addContentView(card")
	require("IncomingCallActivity", "overlayControls?.interruptGesture()")
	require("OverlayTrace", "Log.isLoggable", `getDeclaredField("downCount")`, `getDeclaredField("sentEvents")`)
	for _, name := range []string{"OverlayControls", "OverlayTrace"} {
		src := read(name)
		for _, forbidden := range []string{"Log.d(", "Log.i(", "Log.w(", "Log.e(", "startForegroundService(", "startService(", "startStandby(", "requestPermissions("} {
			if strings.Contains(src, forbidden) {
				t.Errorf("unexpected %s in %s", forbidden, name)
			}
		}
	}
}

func TestOverlayPinnedFenceAndPresentationContract(t *testing.T) {
	for name, parts := range map[string][]string{
		"overlay.go":                       {"!s.fence.registerOverlay(id)", "if presentation != 1", "env.Lifecycle = driver.LifecycleBackground"},
		"handshake.go":                     {"f.state[id] = &surfaceGenState{}", "st.closed = true", "generation != st.active"},
		"android.go":                       {`s.trace.add(from, "received"`, "s.fence.rejection(from, ev.ID, gen)", `s.trace.add(from, "dispatch"`},
		"java/dev/oneo/nsgo/NsgoView.java": {"!gestures.drag.owns(e.getPointerCount(), e.getPointerId(0))", "cancelOverlayTouch()", "downCount++", "sentEvents++"},
		"java/dev/oneo/nsgo/Overlays.java": {"registerFrameCommitCallback", "o.committed = true", "view.isAttachedToWindow() && view.isShown()"},
	} {
		src := locateNsgoModuleSource(t, "internal/platform/android/"+name)
		if src == "" {
			t.Fatal("pinned fork source unavailable: " + name)
		}
		for _, part := range parts {
			if !strings.Contains(src, part) {
				t.Errorf("%s missing %q", name, part)
			}
		}
	}
}

func TestMediaAndQuoteAndroidContracts(t *testing.T) {
	const dir = "app/src/main/java/dev/amadeus/host/"
	read := func(name string) string { return stripKotlinComments(readAndroidHostFile(t, dir+name+".kt")) }
	for name, required := range map[string][]string{
		"AmadeusApp":             {`routes.handle("quote.sync",`, `view.send("call.started"`, `"bindingRevision" to entry.bindingRevision`, `view.send("call.ended"`, "CallQuotes.owns(owner)", "CallQuotes.alarmText(", "AudioBackgroundService.bindEpoch(data)", "AudioBackgroundService.matchesEpoch(data)", `"epoch" to epoch`},
		"AudioBackgroundService": {"!released.get()", "next <= epoch", "released.set(false)", "released.set(runCatching { recorder?.release() }.isSuccess)", `"released" to released.get()`},
		"AlarmReceiver":          {"CallQuotes.create(", "entry.occurrenceId", "entry.text", ".setTimeoutAfter(", `Uri.parse("amadeus://chat")`, "it.subject == subject"},
		"CallQuotes":             {"subject == owner", "current && !redacted", "occurrenceId", "invitationId", "actionId", "revision", "expiresAt > System.currentTimeMillis()", "active.remove(entry.notificationId)", "nm.cancel(it.id)", "next <= revision", "bindingRevision = next", "remoteRevision ?: ++alarmSequence", "remoteRevision <= revision"},
		"IncomingCallActivity":   {"CallQuotes.current(", "CallQuotes.finish(this, owned, true)", "entry === owned", "km.requestDismissKeyguard(", "currentMessage = owned.text"},
		"IncomingCallViews":      {"plainCallText", "offsetByCodePoints"},
	} {
		s := read(name)
		for _, part := range required {
			if !strings.Contains(s, part) {
				t.Errorf("%s missing %q", name, part)
			}
		}
	}
	svc := read("AudioBackgroundService")
	if strings.Count(svc, "AudioRecord(") != 1 || !regexp.MustCompile(`(?s)audioWorker.execute.*?recorder.startRecording\(\).*?finally.*?recorder\?\.stop\(\).*?released.set\(runCatching \{ recorder\?\.release\(\) \}.isSuccess\)`).MatchString(svc) {
		t.Fatal("worker must release before evidence")
	}
	if strings.Contains(read("IncomingCallActivity"), `appendQueryParameter("message"`) {
		t.Fatal("private text in link")
	}
}
