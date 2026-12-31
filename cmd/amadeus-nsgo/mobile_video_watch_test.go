package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
)

func makeColorPNGBytes(t *testing.T, w, h int, noisy bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(42))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if noisy {
				img.SetRGBA(x, y, color.RGBA{
					R: uint8(rng.Intn(256)),
					G: uint8(rng.Intn(256)),
					B: uint8(rng.Intn(256)),
					A: 255,
				})
			} else {
				img.SetRGBA(x, y, color.RGBA{
					R: uint8((x*5 + 30) % 256),
					G: uint8((y*7 + 60) % 256),
					B: uint8(((x+y)*3 + 90) % 256),
					A: 255,
				})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeBlackJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestSensitiveAppBlacklistCoversCoreCategoriesAndAllowsVideoApps(t *testing.T) {
	mustBlock := []string{
		"com.tencent.mm",
		"com.eg.android.AlipayGphone",
		"com.icbc",
		"cmb.pb",
		"com.regional.mobilebank.app",
		"com.x8bit.bitwarden",
		"com.onepassword.android",
		"com.google.android.apps.authenticator2",
		"com.android.mms",
		"com.miui.mms",
		"com.android.settings",
		"com.google.android.permissioncontroller",
		"com.miui.securitycenter",
		"com.android.keychain",
	}
	for _, pkg := range mustBlock {
		blocked, entry := checkSensitivePackage(pkg)
		if !blocked {
			t.Errorf("expected sensitive package %q to be blocked", pkg)
		}
		if entry.Category == "" || entry.Label == "" {
			t.Errorf("blocked package %q missing category/label: %+v", pkg, entry)
		}
	}

	mustAllow := []string{
		"com.ss.android.ugc.aweme",
		"com.smile.gifmaker",
		"tv.danmaku.bili",
		"com.xingin.xhs",
		"com.google.android.youtube",
		"com.instagram.android",
		"com.amadeus.system",
		"",
	}
	for _, pkg := range mustAllow {
		if blocked, entry := checkSensitivePackage(pkg); blocked {
			t.Errorf("expected package %q to be allowed, but blocked as %+v", pkg, entry)
		}
	}

	snap := sensitiveBlacklistSnapshot()
	if snap.Message != sensitiveAppBlockedMessage || snap.Total == 0 || snap.Total != len(snap.Entries) {
		t.Fatalf("unexpected sensitiveBlacklistSnapshot: %+v", snap)
	}
}

func TestMobileCaptureEncodingBlackScreenAndDefenseInDepthBlacklist(t *testing.T) {
	// 1. High-entropy large PNG is scaled to <=1280 and compressed strictly under 190 KiB JPEG.
	bigPNG := makeColorPNGBytes(t, 1600, 900, true)
	replyJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(bigPNG),
		MIME:              "image/png",
		ForegroundPackage: "com.ss.android.ugc.aweme",
		SessionActive:     false,
	})
	res, err := decodeAndVerifyMobileCapture(replyJSON, host.ScreenCaptureRequest{MaxWidth: 1280, JPEGQuality: 75})
	if err != nil {
		t.Fatalf("decodeAndVerifyMobileCapture failed: %v", err)
	}
	if !res.OK || res.MIME != "image/jpeg" || res.Width > 1280 || res.Bytes == 0 || res.Bytes > screenCaptureMaxBytes {
		t.Fatalf("unexpected compressed result: %+v", res)
	}
	if res.ForegroundAppName != "抖音" {
		t.Fatalf("ForegroundAppName = %q, want 抖音", res.ForegroundAppName)
	}

	// 2. Pure black FLAG_SECURE image is rejected with ScreenCaptureErrBlackScreen.
	blackJPG := makeBlackJPEGBytes(t, 360, 640)
	blackJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(blackJPG),
		ForegroundPackage: "tv.danmaku.bili",
	})
	_, err = decodeAndVerifyMobileCapture(blackJSON, host.ScreenCaptureRequest{})
	var scErr *host.ScreenCaptureError
	if !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrBlackScreen {
		t.Fatalf("black screen err = %v, want black_screen", err)
	}

	// 3. Defense-in-depth: even if Kotlin returned ok=true with a sensitive foreground package, Go blocks it.
	sensitiveJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(bigPNG),
		ForegroundPackage: "com.tencent.mm",
	})
	_, err = decodeAndVerifyMobileCapture(sensitiveJSON, host.ScreenCaptureRequest{})
	if !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrBlockedSensitive || !strings.Contains(scErr.Error(), sensitiveAppBlockedMessage) {
		t.Fatalf("sensitive package defense-in-depth err = %v, want blocked_sensitive", err)
	}

	// 4. Error replies from Kotlin map to exact ScreenCaptureError codes.
	for _, code := range []string{
		host.ScreenCaptureErrBlockedSensitive,
		host.ScreenCaptureErrBlackScreen,
		host.ScreenCaptureErrCancelled,
		host.ScreenCaptureErrDenied,
		host.ScreenCaptureErrTimeout,
		host.ScreenCaptureErrInterrupted,
	} {
		raw, _ := json.Marshal(androidHostScreenReply{OK: false, Code: code, Message: "msg-" + code})
		_, err := decodeAndVerifyMobileCapture(raw, host.ScreenCaptureRequest{})
		if !errors.As(err, &scErr) || scErr.Code != code {
			t.Fatalf("code %q mapped to %v", code, err)
		}
	}
}

func TestVideoWatchQuoteRotationTiersAndDelivery(t *testing.T) {
	dayTime := time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local)
	lateTime := time.Date(2026, 12, 30, 23, 45, 0, 0, time.Local)
	last := make(map[string]string)

	// Consecutive calls in the same bucket never repeat the exact same quote.
	q1 := pickVideoWatchLine("com.ss.android.ugc.aweme", 5, dayTime, last, func(int) int { return 0 })
	q2 := pickVideoWatchLine("com.ss.android.ugc.aweme", 5, dayTime, last, func(int) int { return 0 })
	if q1.Text == "" || q2.Text == "" || q1.Text == q2.Text {
		t.Fatalf("expected non-repeating quotes, got q1=%q q2=%q", q1.Text, q2.Text)
	}
	if q1.ClipID != "idle_glance" || q1.Tier != videoWatchTierMild {
		t.Fatalf("5m mild choice = %+v", q1)
	}

	// 15m medium -> idle_sigh; 30m heavy -> angry_react; late night -> yawn_tired / angry_react.
	qMed := pickVideoWatchLine("tv.danmaku.bili", 15, dayTime, last, func(int) int { return 0 })
	if qMed.ClipID != "idle_sigh" || qMed.Tier != videoWatchTierMedium || !strings.Contains(qMed.Text, "15") {
		t.Fatalf("15m medium choice = %+v", qMed)
	}
	qHeavy := pickVideoWatchLine("com.smile.gifmaker", 30, dayTime, last, func(int) int { return 0 })
	if qHeavy.ClipID != "angry_react" || qHeavy.Tier != videoWatchTierHeavy || qHeavy.Emotion != "annoyed" {
		t.Fatalf("30m heavy choice = %+v", qHeavy)
	}
	qLate := pickVideoWatchLine("com.xingin.xhs", 15, lateTime, last, func(int) int { return 0 })
	if qLate.ClipID != "yawn_tired" || !strings.HasPrefix(qLate.Bucket, "late:") {
		t.Fatalf("late night choice = %+v", qLate)
	}

	// Controller delivery: overlay visible -> bubble (no OS notification); overlay hidden -> OS notification + event.
	overlayVis := true
	var overlayTexts []string
	var overlayClips []string
	var notified []host.NotifyRequest
	var emittedEvents []map[string]any
	var lastConfigPayload map[string]any
	enabled := true

	ctrl := newMobileVideoWatchController(mobileVideoWatchOptions{
		Supported: true,
		Config: func() config.VideoWatchConfig {
			return config.VideoWatchConfig{Enabled: enabled, Thresholds: []int{5, 15, 30}}
		},
		CallHost: func(method string, payload any, _ time.Duration, done func([]byte, error)) {
			if method == "usageStats.configure" {
				if m, ok := payload.(map[string]any); ok {
					lastConfigPayload = m
				}
				done([]byte(`{"supported":true,"enabled":false,"permission":"granted","running":false}`), nil)
				return
			}
			done([]byte(`{"supported":true,"enabled":true,"permission":"granted","running":true,"currentPackage":"com.ss.android.ugc.aweme","isVideoApp":true,"continuousSeconds":300,"todayVideoSeconds":900}`), nil)
		},
		IsOverlayVisible: func() bool { return overlayVis },
		IsOverlayMuted:   func() bool { return false },
		ShowOverlayAlert: func(text, emotion, clipID string, _ time.Duration) {
			overlayTexts = append(overlayTexts, text)
			overlayClips = append(overlayClips, clipID)
		},
		Notify: func(req host.NotifyRequest) (bool, error) {
			notified = append(notified, req)
			return true, nil
		},
		EmitEvent: func(ev string, data any) {
			if ev == "videoWatch.threshold" {
				if m, ok := data.(map[string]any); ok {
					emittedEvents = append(emittedEvents, m)
				}
			}
		},
		Now:  func() time.Time { return dayTime },
		IntN: func(int) int { return 0 },
	})

	// 1. Threshold 5m while overlay visible -> overlay bubble only.
	ctrl.SyncConfig()
	if lastConfigPayload["enabled"] != false {
		t.Fatal("boot must not start polling")
	}
	ctrl.setLease(time.Hour)
	if lastConfigPayload["enabled"] != true {
		t.Fatal("explicit lease should start polling")
	}
	choice, fired := ctrl.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{
			Permission:        "granted",
			CurrentPackage:    "com.ss.android.ugc.aweme",
			IsVideoApp:        true,
			ContinuousSeconds: 300,
			TodayVideoSeconds: 300,
			DayKey:            "2026-12-30",
		},
		ThresholdMinutes:  5,
		PackageName:       "com.ss.android.ugc.aweme",
		ContinuousMinutes: 5,
	})
	if !fired || choice.Text == "" || len(overlayTexts) != 1 || len(notified) != 0 {
		t.Fatalf("overlay delivery failed: fired=%v overlay=%v notified=%v", fired, overlayTexts, notified)
	}

	// Duplicate 5m in the same streak is suppressed.
	if _, dupFired := ctrl.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{ContinuousSeconds: 330, DayKey: "2026-12-30"},
		ThresholdMinutes:   5,
		PackageName:        "com.ss.android.ugc.aweme",
		ContinuousMinutes:  5,
	}); dupFired {
		t.Fatal("duplicate 5m threshold in same streak must be suppressed")
	}

	// 2. Threshold 15m while overlay hidden -> OS notification + return-to-app event (never silent).
	overlayVis = false
	_, fired = ctrl.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{
			Permission:        "granted",
			CurrentPackage:    "tv.danmaku.bili",
			IsVideoApp:        true,
			ContinuousSeconds: 900,
			TodayVideoSeconds: 900,
			DayKey:            "2026-12-30",
		},
		ThresholdMinutes:  15,
		PackageName:       "tv.danmaku.bili",
		ContinuousMinutes: 15,
	})
	if !fired || len(notified) != 1 || !strings.Contains(notified[0].Title, "哔哩哔哩") {
		t.Fatalf("hidden overlay notification failed: fired=%v notified=%+v", fired, notified)
	}
	if len(emittedEvents) != 2 || emittedEvents[1]["deliveredOverlay"] != false {
		t.Fatalf("expected queued threshold event with deliveredOverlay=false, got %+v", emittedEvents)
	}

	// 3. Streak reset (ContinuousSeconds==0) allows 5m to trigger cleanly on next binge.
	ctrl.HandleUsageUpdate(platform.UsageStatsSnapshot{ContinuousSeconds: 0, DayKey: "2026-12-30"})
	overlayVis = true
	if _, reFired := ctrl.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{ContinuousSeconds: 300, DayKey: "2026-12-30"},
		ThresholdMinutes:   5,
		PackageName:        "com.ss.android.ugc.aweme",
		ContinuousMinutes:  5,
	}); !reFired {
		t.Fatal("expected 5m threshold to trigger again after streak reset")
	}

	// 4. Disabling syncs enabled=false to Kotlin so native watcher is destroyed.
	enabled = false
	ctrl.SyncConfig()
	if lastConfigPayload == nil || lastConfigPayload["enabled"] != false {
		t.Fatalf("SyncConfig did not propagate enabled=false: %+v", lastConfigPayload)
	}
}
