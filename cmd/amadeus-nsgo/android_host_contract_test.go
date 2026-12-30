package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

type androidManifestDoc struct {
	XMLName     xml.Name `xml:"manifest"`
	Application struct {
		Activities []struct {
			Name               string `xml:"http://schemas.android.com/apk/res/android name,attr"`
			TaskAffinity       string `xml:"http://schemas.android.com/apk/res/android taskAffinity,attr"`
			HasTaskAffinity    bool
			ExcludeFromRecents string `xml:"http://schemas.android.com/apk/res/android excludeFromRecents,attr"`
			Exported           string `xml:"http://schemas.android.com/apk/res/android exported,attr"`
			LaunchMode         string `xml:"http://schemas.android.com/apk/res/android launchMode,attr"`
		} `xml:"activity"`
	} `xml:"application"`
}

func readAndroidHostFile(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join("..", "..", "android-host", rel)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(raw)
}

func TestAndroidManifestXMLAndScreenCaptureTaskAffinity(t *testing.T) {
	raw := readAndroidHostFile(t, filepath.Join("app", "src", "main", "AndroidManifest.xml"))

	// Validate well-formed XML and extract exact attribute presence via xml.Decoder.
	dec := xml.NewDecoder(strings.NewReader(raw))
	foundScreenCap := false
	hasTaskAffinityAttr := false
	taskAffinityVal := ""
	excludeRecents := ""
	exported := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("AndroidManifest.xml XML parse error: %v", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "activity" {
			continue
		}
		var name, aff, excl, exp string
		var sawAff bool
		for _, a := range se.Attr {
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
			}
		}
		if name == ".ScreenCapturePermissionActivity" {
			foundScreenCap = true
			hasTaskAffinityAttr = sawAff
			taskAffinityVal = aff
			excludeRecents = excl
			exported = exp
		}
	}

	if !foundScreenCap {
		t.Fatal("AndroidManifest.xml missing .ScreenCapturePermissionActivity")
	}
	if !hasTaskAffinityAttr || taskAffinityVal != "" {
		t.Fatalf("C3: ScreenCapturePermissionActivity must declare android:taskAffinity=\"\" (found=%v val=%q)", hasTaskAffinityAttr, taskAffinityVal)
	}
	if excludeRecents != "true" || exported != "false" {
		t.Fatalf("C3: ScreenCapturePermissionActivity attrs mismatch: excludeFromRecents=%q exported=%q", excludeRecents, exported)
	}

	// Verify ScreenCapturePermissionActivity uses finishAndRemoveTask and EXCLUDE_FROM_RECENTS.
	kt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "ScreenCapturePermissionActivity.kt"))
	if !strings.Contains(kt, "FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS") {
		t.Fatal("C3: ScreenCapturePermissionActivity.kt should include FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS")
	}
	if !strings.Contains(kt, "finishAndRemoveTask()") {
		t.Fatal("C3: ScreenCapturePermissionActivity.kt should call finishAndRemoveTask() to drop trampoline task cleanly")
	}
}

func TestAndroidHostMinSdk28AndKotlinContracts(t *testing.T) {
	// C1: minSdk = 28 (matches NSGo v0.7.0 AAR minSdkVersion=28).
	gradle := readAndroidHostFile(t, filepath.Join("app", "build.gradle.kts"))
	if !strings.Contains(gradle, "minSdk = 28") {
		t.Fatalf("C1: android-host/app/build.gradle.kts must set minSdk = 28")
	}
	if strings.Contains(gradle, "minSdk = 26") {
		t.Fatalf("C1: stale minSdk = 26 still present in build.gradle.kts")
	}

	// C6 + C11 + C13: MainActivity contracts.
	mainKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "MainActivity.kt"))
	if !strings.Contains(mainKt, "override fun onRequestPermissionsResult") || !strings.Contains(mainKt, "nsgoView.permissionResult(") {
		t.Fatal("C13: MainActivity.kt must forward onRequestPermissionsResult to nsgoView.permissionResult")
	}
	if !strings.Contains(mainKt, "override fun setPictureInPictureParams") || !strings.Contains(mainKt, "override fun onWindowFocusChanged") {
		t.Fatal("C6: MainActivity.kt must guard setPictureInPictureParams and onWindowFocusChanged against NSGo VideoPictureInPicture overwrite")
	}
	// Check non-comment code lines so explanatory comments don't trigger false positives.
	var nonCommentMain strings.Builder
	for _, line := range strings.Split(mainKt, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		nonCommentMain.WriteString(line)
		nonCommentMain.WriteByte('\n')
	}
	if strings.Contains(nonCommentMain.String(), `"amadeusIncomingCall"`) {
		t.Fatal("C11: MainActivity.kt must not double-dispatch incoming calls via both openLink and nsgoView.send(\"amadeusIncomingCall\")")
	}

	// C7: UsageStatsWatcher & ScreenCaptureManager fail-closed privacy contracts.
	usageKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "UsageStatsWatcher.kt"))
	if !strings.Contains(usageKt, "if (!hasUsageStatsPermission(appContext))") {
		t.Fatal("C7: UsageStatsWatcher.currentForegroundPackage must check hasUsageStatsPermission before returning any package")
	}
	mgrKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "ScreenCaptureManager.kt"))
	if !strings.Contains(mgrKt, `"usage_permission_required"`) || !strings.Contains(mgrKt, "if (fgPkg.isEmpty())") {
		t.Fatal("C7: ScreenCaptureManager must fail-closed when UsageStats permission is missing or foreground package is empty")
	}

	// C9: ScreenProjectionService first-frame forceRedraw=true + listener registered before surface toggle.
	projKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "ScreenProjectionService.kt"))
	if strings.Contains(projKt, "forceRedraw = false") {
		t.Fatal("C9: ScreenProjectionService must not leave first capture with forceRedraw = false")
	}
	listenIdx := strings.Index(projKt, "reader.setOnImageAvailableListener(")
	redrawIdx := strings.Index(projKt, "if (forceRedraw)")
	if listenIdx < 0 || redrawIdx < 0 || listenIdx > redrawIdx {
		t.Fatal("C9: ScreenProjectionService must register OnImageAvailableListener BEFORE toggling vd.surface for forceRedraw")
	}
	// L8: worker catches Throwable so Bitmap/OOM failures never crash the HandlerThread.
	if !strings.Contains(projKt, "catch (t: Throwable)") {
		t.Fatal("L8: ScreenProjectionService worker must catch Throwable around processImageAndRespond")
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
				if tokErr.Error() == "EOF" {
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

	// M5 + M6 + L5: AndroidManifest contracts.
	manifest := readAndroidHostFile(t, filepath.Join("app", "src", "main", "AndroidManifest.xml"))
	if !strings.Contains(manifest, `android.permission.ACCESS_COARSE_LOCATION`) {
		t.Fatal("M6: AndroidManifest.xml must declare ACCESS_COARSE_LOCATION")
	}
	if !strings.Contains(manifest, "<queries>") || !strings.Contains(manifest, `com.miui.securitycenter`) {
		t.Fatal("M5: AndroidManifest.xml must declare <queries> OEM packages for Android 11+ visibility")
	}
	if strings.Contains(manifest, `LOCKED_BOOT_COMPLETED`) {
		t.Fatal("L5: BootReceiver without directBootAware must not declare LOCKED_BOOT_COMPLETED")
	}

	// H2 + L4: AudioBackgroundService catches SecurityException and promotes before capturing=true.
	audioKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "AudioBackgroundService.kt"))
	if !strings.Contains(audioKt, "catch (e: SecurityException)") {
		t.Fatal("H2: AudioBackgroundService must catch SecurityException in promoteForeground")
	}
	promIdx := strings.Index(audioKt, "if (promoteForeground(withMic = true))")
	capIdx := strings.Index(audioKt, "capturing.set(true)")
	if promIdx < 0 || capIdx < 0 || capIdx < promIdx {
		t.Fatal("H2: AudioBackgroundService must set capturing.set(true) only AFTER promoteForeground(withMic = true) succeeds")
	}

	// H3 + M9: MainActivity forwards onBackPressed -> nsgoView.back() and guards PiP foreground state.
	mainKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "MainActivity.kt"))
	if !strings.Contains(mainKt, "override fun onBackPressed()") || !strings.Contains(mainKt, "nsgoView.back()") {
		t.Fatal("H3: MainActivity must override onBackPressed() and forward to nsgoView.back()")
	}
	if !strings.Contains(mainKt, "!isInPictureInPictureMode") {
		t.Fatal("M9: MainActivity must factor !isInPictureInPictureMode into onActivityForegroundChanged")
	}

	// H4 + M1: ScreenCaptureManager timeout cleanup + post-capture live foreground re-check.
	mgrKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "ScreenCaptureManager.kt"))
	if !strings.Contains(mgrKt, "PENDING_CAPTURE_TIMEOUT_MS") || !strings.Contains(mgrKt, "armPendingTimeoutLocked()") {
		t.Fatal("H4: ScreenCaptureManager must arm a local timeout to unstick pendingCallback")
	}
	if !strings.Contains(mgrKt, "val liveMatch = ScreenCaptureBlacklist.isSensitivePackage(livePkg)") {
		t.Fatal("M1: ScreenCaptureManager.deliverCaptureSuccess must re-verify live foreground package post-capture")
	}

	// H5 + M3 + M4: IncomingCallActivity singleTop onNewIntent, answered=1, cancel/error do not launch.
	callKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "IncomingCallActivity.kt"))
	if !strings.Contains(callKt, "override fun onNewIntent(") {
		t.Fatal("M4: IncomingCallActivity must override onNewIntent")
	}
	if !strings.Contains(callKt, `appendQueryParameter("answered", "1")`) {
		t.Fatal("H5: IncomingCallActivity.answerCall must pass answered=1 so Go routes directly to /voice")
	}
	if strings.Contains(callKt, "onDismissCancelled() = launch()") || strings.Contains(callKt, "onDismissError() = launch()") {
		t.Fatal("M3: IncomingCallActivity must not call launch() on keyguard cancel/error")
	}

	// M4 + L1: AlarmReceiver distinct actions, isolated notificationIdFor, no autoCancel+ongoing mix.
	alarmKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "AlarmReceiver.kt"))
	if !strings.Contains(alarmKt, "ACTION_PROACTIVE_CALL") || !strings.Contains(alarmKt, "ACTION_USER_ALARM") || !strings.Contains(alarmKt, "fun notificationIdFor(") {
		t.Fatal("M4/L1: AlarmReceiver must isolate PendingIntent actions and notification IDs")
	}
	if strings.Contains(alarmKt, ".setAutoCancel(true)") {
		t.Fatal("M4: ongoing incoming-call notification must not mix setAutoCancel(true)")
	}

	// M5 + L3: OemSettingsHelper explicit ComponentName bypasses canResolve, openAppDetails returns Boolean.
	oemKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "OemSettingsHelper.kt"))
	if !strings.Contains(oemKt, "intent.component == null && !canResolve(") || !strings.Contains(oemKt, "private fun openAppDetails(context: Context): Boolean") {
		t.Fatal("M5: OemSettingsHelper must allow explicit ComponentName starts and return real openAppDetails status")
	}

	// Item 2 + M1 + M2 + L2 + L6: UsageStatsWatcher multi-tier lookback + UsageStats fallback + KeyguardManager.
	usageKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "UsageStatsWatcher.kt"))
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

	// M10: AmadeusApp deferred surface-0 detach grace window & exact Kotlin view.handle count = 33.
	appKt := readAndroidHostFile(t, filepath.Join("app", "src", "main", "java", "dev", "amadeus", "host", "AmadeusApp.kt"))
	if !strings.Contains(appKt, "SURFACE_DETACH_GRACE_MS") || !strings.Contains(appKt, "scheduleDeferredDetachIfIdle()") {
		t.Fatal("M10: AmadeusApp must defer surface-0 detach across async overlay.state races")
	}

	// Bridge op count invariants (WebView SupportedBridgeOps = 61, Kotlin view.handle = 33).
	if got := len(host.SupportedBridgeOps()); got != 61 {
		t.Fatalf("WebView SupportedBridgeOps count = %d, want 61 (44 baseline + 17 new)", got)
	}
	reHandle := regexp.MustCompile(`view\.handle\("([^"]+)"\)`)
	if got := len(reHandle.FindAllStringSubmatch(appKt, -1)); got != 33 {
		t.Fatalf("Kotlin AmadeusApp view.handle count = %d, want 33 (16 baseline + 17 new)", got)
	}
}
