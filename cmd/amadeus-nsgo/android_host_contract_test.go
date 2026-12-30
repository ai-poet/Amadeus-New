package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
}
