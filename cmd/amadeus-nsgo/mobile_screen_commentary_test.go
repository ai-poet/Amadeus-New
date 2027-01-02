package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/ai-poet/amadeus-system-new/web"
)

func TestMobileScreenCommentaryStateMachineDirectGoAndCloudFallback(t *testing.T) {
	// Verify WAV header encoding.
	pcm := make([]byte, 4800) // 100ms @ 24kHz mono 16-bit
	wav := encodePCM16WAV(pcm, 24000)
	if len(wav) != 44+len(pcm) || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("invalid WAV header: len=%d magic=%q", len(wav), string(wav[:12]))
	}
	if gotRate := binary.LittleEndian.Uint32(wav[24:28]); gotRate != 24000 {
		t.Fatalf("WAV sample rate = %d, want 24000", gotRate)
	}

	var mu sync.Mutex
	var bubbles []string
	var wavPlayed []int
	var syncedSub string
	var stoppedHost bool
	enabled := false
	localMode := true
	var captureErr error
	var directPrompt string

	ctrl := newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Supported: func() bool { return true },
		Enabled:   func() bool { return enabled },
		CaptureScreen: func(_ context.Context, req host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			if captureErr != nil {
				return host.ScreenCaptureResult{}, captureErr
			}
			return host.ScreenCaptureResult{
				OK:                true,
				ImageBase64:       "RkFLRV9KUEVH",
				MIME:              "image/jpeg",
				Width:             720,
				Height:            1280,
				Bytes:             2048,
				CapturedAt:        "2026-12-30T10:00:00Z",
				ForegroundPackage: "com.ss.android.ugc.aweme",
				ForegroundAppName: "抖音",
				SessionActive:     req.KeepSession,
			}, nil
		},
		CallHost: func(method string, _ any, _ time.Duration, done func([]byte, error)) {
			if method == "screen.stopSession" {
				stoppedHost = true
				done([]byte(`{"sessionActive":false}`), nil)
				return
			}
			done([]byte(`{"sessionActive":false}`), nil)
		},
		IsLocalBackend: func() bool { return localMode },
		SupportsTTS:    func() bool { return true },
		DirectCommentary: func(_ context.Context, dataURL, prompt string, wantTTS bool) (directCommentaryResult, error) {
			directPrompt = prompt
			if !strings.HasPrefix(dataURL, "data:image/jpeg;base64,") {
				return directCommentaryResult{}, errors.New("bad data url")
			}
			return directCommentaryResult{
				Text:       "这猫跳得也太离谱了吧，重力学不存在了吗？",
				Emotion:    "surprised",
				PCM:        pcm,
				SampleRate: 24000,
			}, nil
		},
		PlayWAV: func(w []byte) bool {
			mu.Lock()
			wavPlayed = append(wavPlayed, len(w))
			mu.Unlock()
			return true
		},
		ShowOverlayBubble: func(text, _, _ string, _ time.Duration, _ bool, _ string) {
			mu.Lock()
			bubbles = append(bubbles, text)
			mu.Unlock()
		},
		SyncStageSubtitle: func(text, _ string) {
			syncedSub = text
		},
		AckWaitTimeout:   60 * time.Millisecond,
		ReplyWaitTimeout: 200 * time.Millisecond,
	})

	// 1. Disabled gate refuses cleanly without calling capture.
	res := ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if res.Status != "disabled" || res.Code != host.ScreenCaptureErrDisabled {
		t.Fatalf("disabled look = %+v", res)
	}

	// 2. Blocked sensitive app shows friendly privacy message.
	enabled = true
	captureErr = &host.ScreenCaptureError{Code: host.ScreenCaptureErrBlockedSensitive, Message: sensitiveAppBlockedMessage}
	res = ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if res.Status != "blocked_sensitive" || !strings.Contains(res.Message, sensitiveAppBlockedMessage) {
		t.Fatalf("blocked_sensitive look = %+v", res)
	}

	// 3. Direct-Go local BYOK happy path (headless, with anti-injection notice + WAV TTS playback).
	captureErr = nil
	res = ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if res.Status != "ok" || res.Mode != "direct-go" || !res.TTSPlayed || res.AppName != "抖音" {
		t.Fatalf("direct-go look = %+v", res)
	}
	if !strings.Contains(directPrompt, mobileLookUntrustedNotice) || strings.Contains(directPrompt, res.AppName) {
		t.Fatalf("direct prompt missing anti-injection notice: %q", directPrompt)
	}
	if syncedSub != res.Commentary || len(wavPlayed) != 1 {
		t.Fatalf("expected subtitle sync and WAV playback, syncedSub=%q wavPlayed=%v", syncedSub, wavPlayed)
	}

	// 4. Cloud mode with backgrounded/frozen WebView degrades honestly to pending_foreground (RAM only).
	localMode = false
	res = ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "stage"})
	if res.Status != "cancelled" || ctrl.ConsumePendingLook().Pending || ctrl.snapshot().LastResult != nil {
		t.Fatalf("backgrounded stage retained a frame or result: %+v", res)
	}
	res = ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if res.Status != "pending_foreground" || res.Mode != "webview" {
		t.Fatalf("expected pending_foreground degradation, got %+v", res)
	}
	pending := ctrl.ConsumePendingLook()
	if !pending.Pending || pending.ImageBase64 != "RkFLRV9KUEVH" || !strings.Contains(pending.Prompt, mobileLookUntrustedNotice) {
		t.Fatalf("ConsumePendingLook = %+v", pending)
	}
	if again := ctrl.ConsumePendingLook(); again.Pending {
		t.Fatal("pending RAM frame must be cleared once consumed")
	}

	// 5. Cloud mode with active WebView completes round-trip via AckLook.
	var emittedFrame host.PendingLookFrame
	ctrl.emitEvent = func(ev string, data any) {
		if ev == "screen.lookFrame" {
			if f, ok := data.(host.PendingLookFrame); ok {
				emittedFrame = f
				go func(reqID string) {
					_ = ctrl.AckLook(host.MobileScreenLookAck{RequestID: reqID, Status: "accepted"})
					_ = ctrl.AckLook(host.MobileScreenLookAck{RequestID: reqID, Status: "reply", Text: "云端看到啦，很有趣呢。", Emotion: "happy"})
				}(f.RequestID)
			}
		}
	}
	res = ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if res.Status != "ok" || res.Mode != "webview" || res.Commentary != "云端看到啦，很有趣呢。" || emittedFrame.RequestID == "" {
		t.Fatalf("active webview look = %+v", res)
	}

	keep := true
	res = ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "stage", KeepSession: &keep, PreviousLooks: []string{"上一帧摘要"}})
	if res.Status != "ok" || ctrl.snapshot().SessionActive || ctrl.snapshot().LastResult != nil || !strings.Contains(emittedFrame.Prompt, "上一帧摘要") || strings.Contains(emittedFrame.Prompt, "抖音") {
		t.Fatalf("stage retained projection, replayed commentary or lost summary: %+v", res)
	}

	// 6. Short-session prefs & StopSession call Kotlin screen.stopSession.
	st := ctrl.SetSessionPrefs(host.MobileScreenSessionPrefsRequest{KeepSession: true, SessionTTLSec: 180})
	if !st.KeepSession || st.SessionTTLSec != 180 {
		t.Fatalf("SetSessionPrefs = %+v", st)
	}
	_ = ctrl.StopSession()
	if !stoppedHost {
		t.Fatal("StopSession did not invoke Kotlin screen.stopSession")
	}
}

func TestMobileOverlayRendersLookButtonAndStopProjectionMenu(t *testing.T) {
	webFS, err := web.Dist()
	if err != nil {
		t.Fatalf("web.Dist: %v", err)
	}
	var lookCount int
	var stopProjCount int
	var navTarget string
	var ctrl *mobilePetOverlayController

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hub := newStageStateHub(cx)
		ctrl = newMobilePetOverlayController(mobileOverlayControllerOptions{
			Scope:            cx,
			WebFS:            webFS,
			Hub:              hub,
			NavigateTo:       func(p string) { navTarget = p },
			OnLookOnce:       func() { lookCount++ },
			OnStopProjection: func() { stopProjCount++ },
		})
		return ctrl.renderOverlayContent(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Size(156, 252))

	// The capture action is in the panel.
	app.Press("id:mobile-pet-phone")
	app.Press("id:mobile-pet-panel-look")
	app.Press("id:mobile-pet-panel-collapse")
	if lookCount != 1 {
		t.Fatalf("lookCount after panel press = %d, want 1", lookCount)
	}

	// Menu exposes "看看这条" and conditional "结束投屏" when projection is active.
	ctrl.SetProjectionActive(true)
	app.Settle()
	app.Press("id:mobile-pet-menu-btn")
	app.Find("id:mobile-pet-menu-look")
	app.Find("id:mobile-pet-menu-stop-proj")
	app.Press("id:mobile-pet-menu-stop-proj")
	if stopProjCount != 1 {
		t.Fatalf("stopProjCount = %d, want 1", stopProjCount)
	}

	// Decorative bubbles share the phone button. Follow a custom route explicitly in the panel.
	ctrl.ShowAlertBubble("请先开启看屏开关", "shy", "idle_sigh", 5*time.Second, true, "/system")
	app.Settle()
	app.Find("id:mobile-pet-bubble")
	app.Press("id:mobile-pet-phone")
	app.Press("id:mobile-pet-bubble-route")
	if navTarget != "/system" {
		t.Fatalf("bubble tap navTarget = %q, want /system", navTarget)
	}
}

func makeBlackWithBrightSystemBarsJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	topBar := (h * 6) / 100
	botBar := h - (h*5)/100
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if y < topBar || y >= botBar {
				// Bright white status bar / navigation bar pixels that used to defeat naive check.
				img.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeDarkModeUIJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Realistic dark-mode UI background (#161823) + light text rows.
			if y%40 < 6 && x > 40 && x < w-40 {
				img.SetRGBA(x, y, color.RGBA{R: 210, G: 210, B: 220, A: 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{R: 22, G: 24, B: 35, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestL1FailClosedEmptyPackageCroppedBlackScreenAndOverlayHideRestore(t *testing.T) {
	colorPNG := makeColorPNGBytes(t, 400, 800, false)
	var scErr *host.ScreenCaptureError

	// 1. C7: Empty foregroundPackage MUST be rejected fail-closed.
	emptyPkgJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(colorPNG),
		MIME:              "image/png",
		ForegroundPackage: "",
	})
	_, err := decodeAndVerifyMobileCapture(emptyPkgJSON, host.ScreenCaptureRequest{})
	if !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrBlockedSensitive {
		t.Fatalf("C7: empty foregroundPackage err = %v, want blocked_sensitive", err)
	}

	// 2. C7: usage_permission_required error code maps cleanly.
	permJSON, _ := json.Marshal(androidHostScreenReply{
		OK:      false,
		Code:    host.ScreenCaptureErrUsagePermissionRequired,
		Message: "请先授予使用情况访问权限",
	})
	_, err = decodeAndVerifyMobileCapture(permJSON, host.ScreenCaptureRequest{})
	if !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrUsagePermissionRequired {
		t.Fatalf("C7: usage_permission_required err = %v", err)
	}

	// 3. C7: FLAG_SECURE black screen with bright top status bar & bottom nav bar is STILL detected.
	barsBlack := makeBlackWithBrightSystemBarsJPEGBytes(t, 360, 780)
	barsJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(barsBlack),
		ForegroundPackage: "com.ss.android.ugc.aweme",
	})
	_, err = decodeAndVerifyMobileCapture(barsJSON, host.ScreenCaptureRequest{})
	if !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrBlackScreen {
		t.Fatalf("C7: black screen with bright status/nav bars err = %v, want black_screen", err)
	}

	// 4. C7: Realistic dark-mode UI is NOT falsely flagged as black_screen.
	darkUI := makeDarkModeUIJPEGBytes(t, 360, 780)
	darkJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(darkUI),
		ForegroundPackage: "com.ss.android.ugc.aweme",
	})
	res, err := decodeAndVerifyMobileCapture(darkJSON, host.ScreenCaptureRequest{})
	if err != nil || !res.OK {
		t.Fatalf("C7: dark-mode UI should be allowed, got res=%+v err=%v", res, err)
	}

	// 5. C7 + C8 + C9: Overlay temporarily hides before capture & restores after;
	// BYOK direct-go error returns error directly (never falls through to pending_foreground);
	// AckLook("accepted") clears pendingFrame immediately.
	var events []string
	localMode := true
	directErr := errors.New("HTTP 400: model does not support image input")
	ctrl := newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Supported: func() bool { return true },
		Enabled:   func() bool { return true },
		HideOverlayForCapture: func(context.Context) (func(), error) {
			events = append(events, "hide")
			return func() { events = append(events, "restore") }, nil
		},
		CaptureScreen: func(_ context.Context, _ host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			events = append(events, "capture")
			return host.ScreenCaptureResult{
				OK:                true,
				ImageBase64:       "RkFLRQ==",
				MIME:              "image/jpeg",
				ForegroundPackage: "com.ss.android.ugc.aweme",
				ForegroundAppName: "抖音",
			}, nil
		},
		IsLocalBackend: func() bool { return localMode },
		DirectCommentary: func(_ context.Context, _, _ string, _ bool) (directCommentaryResult, error) {
			return directCommentaryResult{}, directErr
		},
		AckWaitTimeout:   50 * time.Millisecond,
		ReplyWaitTimeout: 100 * time.Millisecond,
	})

	byokRes := ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if strings.Join(events, ",") != "hide,capture,restore" {
		t.Fatalf("C7: overlay hide/capture/restore order = %v, want [hide capture restore]", events)
	}
	if byokRes.Status != "error" || byokRes.Mode != "direct-go" || !strings.Contains(byokRes.Message, "HTTP 400") {
		t.Fatalf("C9: BYOK vision error must report direct-go error instead of pending_foreground, got %+v", byokRes)
	}
	if p := ctrl.ConsumePendingLook(); p.Pending {
		t.Fatal("C9: failed BYOK direct-go must not leave pendingFrame for WebView")
	}

	// C8: AckLook("accepted") clears pendingFrame immediately so foreground consume cannot duplicate it.
	localMode = false
	acceptedCleared := make(chan bool, 1)
	ctrl.emitEvent = func(ev string, data any) {
		if ev == "screen.lookFrame" {
			f := data.(host.PendingLookFrame)
			go func() {
				_ = ctrl.AckLook(host.MobileScreenLookAck{RequestID: f.RequestID, Status: "accepted"})
				p := ctrl.ConsumePendingLook()
				acceptedCleared <- !p.Pending
				_ = ctrl.AckLook(host.MobileScreenLookAck{RequestID: f.RequestID, Status: "reply", Text: "完成！", Emotion: "happy"})
			}()
		}
	}
	cloudRes := ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if cloudRes.Status != "ok" || !<-acceptedCleared {
		t.Fatalf("C8: AckLook(accepted) must clear pendingFrame immediately, cloudRes=%+v", cloudRes)
	}
}

func TestL1StopSessionOnTimeoutBlacklistCancelMasterSwitchAndMutedL0(t *testing.T) {
	// 1. C12: startAndroidScreenCaptureWithCaller calls screen.stopSession on cancel/timeout
	// and on Go defense-in-depth blacklist reject.
	var mu sync.Mutex
	stopCalls := 0
	callHost := func(method string, _ any, _ time.Duration, done func([]byte, error)) {
		if method == "screen.stopSession" {
			mu.Lock()
			stopCalls++
			mu.Unlock()
			done([]byte(`{"sessionActive":false}`), nil)
			return
		}
		if method == "screen.capture" {
			// Simulate Go defense-in-depth catching a sensitive package with sessionActive=true.
			colorPNG := makeColorPNGBytes(t, 200, 200, false)
			raw, _ := json.Marshal(androidHostScreenReply{
				OK:                true,
				ImageBase64:       base64.StdEncoding.EncodeToString(colorPNG),
				ForegroundPackage: "com.tencent.mm",
				SessionActive:     true,
			})
			done(raw, nil)
		}
	}
	doneCh := make(chan error, 1)
	_ = startAndroidScreenCaptureWithCaller(callHost, host.ScreenCaptureRequest{KeepSession: true}, func(_ host.ScreenCaptureResult, err error) {
		doneCh <- err
	})
	if err := <-doneCh; err == nil {
		t.Fatal("expected Go defense-in-depth sensitive reject")
	}
	mu.Lock()
	gotStops := stopCalls
	mu.Unlock()
	if gotStops < 1 {
		t.Fatalf("C12: Go blacklist reject must invoke screen.stopSession, got %d", gotStops)
	}

	// Timeout / cancel also invokes screen.stopSession.
	stopCalls = 0
	cancel := startAndroidScreenCaptureWithCaller(func(method string, _ any, _ time.Duration, done func([]byte, error)) {
		if method == "screen.stopSession" {
			mu.Lock()
			stopCalls++
			mu.Unlock()
			done([]byte(`{"sessionActive":false}`), nil)
		}
		// Never answer screen.capture to simulate 45s timeout/cancellation.
	}, host.ScreenCaptureRequest{}, func(host.ScreenCaptureResult, error) {})
	cancel()
	mu.Lock()
	gotStops = stopCalls
	mu.Unlock()
	if gotStops < 1 {
		t.Fatalf("C12: cancel/timeout must invoke screen.stopSession, got %d", gotStops)
	}

	// Master switch disabled (OnCapabilitiesChanged) stops active session.
	stopCalls = 0
	enabled := true
	ctrl := newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Supported: func() bool { return true },
		Enabled:   func() bool { return enabled },
		CallHost: func(method string, _ any, _ time.Duration, done func([]byte, error)) {
			if method == "screen.stopSession" {
				mu.Lock()
				stopCalls++
				mu.Unlock()
			}
			done([]byte(`{"sessionActive":false}`), nil)
		},
	})
	ctrl.setSessionState(true, "2026-12-30T12:00:00Z")
	enabled = false
	ctrl.OnCapabilitiesChanged()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := stopCalls
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotStops = stopCalls
	mu.Unlock()
	if gotStops < 1 {
		t.Fatalf("C12: disabling master switch must invoke screen.stopSession, got %d", gotStops)
	}

	// 2. C13 + unified mute semantics: L0 muted visible overlay shows a silent visual
	// bubble on the overlay (not dropped!) and does NOT send an OS notification.
	notifiedCount := 0
	bubbleCount := 0
	vwCtrl := newMobileVideoWatchController(mobileVideoWatchOptions{
		Supported:        true,
		Config:           func() config.VideoWatchConfig { return config.VideoWatchConfig{Enabled: true, Thresholds: []int{5}} },
		IsOverlayVisible: func() bool { return true },
		IsOverlayMuted:   func() bool { return true },
		ShowOverlayAlert: func(text, _, _ string, _ time.Duration) {
			if text != "" {
				bubbleCount++
			}
		},
		Notify: func(host.NotifyRequest) (bool, error) {
			notifiedCount++
			return true, nil
		},
	})
	vwCtrl.setLease(time.Hour)
	_, fired := vwCtrl.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{
			Permission:        "granted",
			CurrentPackage:    "com.ss.android.ugc.aweme",
			IsVideoApp:        true,
			ContinuousSeconds: 300,
			DayKey:            "2026-12-30",
		},
		ThresholdMinutes:  5,
		PackageName:       "com.ss.android.ugc.aweme",
		ContinuousMinutes: 5,
	})
	if !fired || notifiedCount != 0 || bubbleCount != 1 {
		t.Fatalf("muted visible overlay must show silent visual bubble and skip OS notify, fired=%v bubble=%d notified=%d", fired, bubbleCount, notifiedCount)
	}
}

func TestMobileVideoWatchNotifyAsyncNoEngineDeadlockAndActivePendingFrameTTL(t *testing.T) {
	// 1. H6: Simulate a single-threaded NSGo engine loop where cx.Post queues work
	// that only runs AFTER the currently running OnHostEvent callback returns.
	// Calling ScopeHost.Notify synchronously here would deadlock for 5s; NotifyAsync
	// must return immediately and deliver the notification on the next engine tick.
	sh := newScopeHost(nil)
	var postedQueue []func()
	var queueMu sync.Mutex
	var shownNotifs []core.Notification
	sh.Attach(scopeOps{
		post: func(fn func()) bool {
			queueMu.Lock()
			postedQueue = append(postedQueue, fn)
			queueMu.Unlock()
			return true
		},
		notificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:       func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		showNotification: func(n core.Notification, done func(bool)) error {
			shownNotifs = append(shownNotifs, n)
			if done != nil {
				done(true)
			}
			return nil
		},
	})

	var notifyErr error
	vwCtrl := newMobileVideoWatchController(mobileVideoWatchOptions{
		Supported:        true,
		Config:           func() config.VideoWatchConfig { return config.VideoWatchConfig{Enabled: true, Thresholds: []int{5}} },
		IsOverlayVisible: func() bool { return false },
		IsOverlayMuted:   func() bool { return false },
		Notify: func(req host.NotifyRequest) (bool, error) {
			sh.NotifyAsync(req, func(err error) { notifyErr = err })
			return true, nil
		},
	})

	start := time.Now()
	vwCtrl.setLease(time.Hour)
	_, fired := vwCtrl.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{
			Permission:        "granted",
			CurrentPackage:    "com.ss.android.ugc.aweme",
			IsVideoApp:        true,
			ContinuousSeconds: 300,
			DayKey:            "2026-12-30",
		},
		ThresholdMinutes:  5,
		PackageName:       "com.ss.android.ugc.aweme",
		ContinuousMinutes: 5,
	})
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("H6: HandleUsageThreshold blocked engine goroutine for %v (self-deadlock!)", elapsed)
	}
	if !fired {
		t.Fatal("H6: expected threshold to fire")
	}
	// Drain queued engine tasks (simulating next tick after OnHostEvent returns).
	queueMu.Lock()
	tasks := append([]func(){}, postedQueue...)
	postedQueue = nil
	queueMu.Unlock()
	for _, fn := range tasks {
		fn()
	}
	if notifyErr != nil || len(shownNotifs) != 1 || shownNotifs[0].ID != "amadeus:videowatch:5" {
		t.Fatalf("H6: async notification delivery failed: err=%v shown=%+v", notifyErr, shownNotifs)
	}

	// 2. Item 5: pendingFrame must be actively purged by timer after TTL even when
	// nobody polls Status() or ConsumePendingLook(), and must notify OnFrameConsumed.
	var dropCalls atomic.Int32
	scrCtrl := newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Supported:       func() bool { return true },
		Enabled:         func() bool { return true },
		IsLocalBackend:  func() bool { return false },
		AckWaitTimeout:  20 * time.Millisecond,
		PendingFrameTTL: 60 * time.Millisecond,
		OnFrameConsumed: func() { dropCalls.Add(1) },
		CaptureScreen: func(_ context.Context, _ host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			return host.ScreenCaptureResult{
				OK:                true,
				ImageBase64:       "RkFLRQ==",
				MIME:              "image/jpeg",
				ForegroundPackage: "com.ss.android.ugc.aweme",
				ForegroundAppName: "抖音",
				CapturedAt:        "2026-12-30T12:00:00Z",
			}, nil
		},
	})
	res := scrCtrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	if res.Status != "pending_foreground" {
		t.Fatalf("expected pending_foreground, got %+v", res)
	}
	// Wait past 60ms TTL WITHOUT calling Status() or ConsumePendingLook(), then inspect RAM field directly.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		scrCtrl.mu.Lock()
		cleared := scrCtrl.pendingFrame == nil
		scrCtrl.mu.Unlock()
		if cleared && dropCalls.Load() >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	scrCtrl.mu.Lock()
	stillHeld := scrCtrl.pendingFrame != nil
	scrCtrl.mu.Unlock()
	if stillHeld {
		t.Fatal("pendingFrame was not actively cleared by TTL timer")
	}
	if dropCalls.Load() < 1 {
		t.Fatalf("expected OnFrameConsumed to fire on TTL expiry, got %d", dropCalls.Load())
	}

	// 3. H5: Answered lock-screen call navigates straight to /voice?from=call without /call re-ringing.
	if got := incomingCallNavigationTarget(platform.IncomingCall{
		Source:   "amadeus",
		AlarmID:  "amadeus:callme",
		Message:  "喂？",
		Answered: true,
	}); got != "/voice?from=call" {
		t.Fatalf("H5: answered call target = %q, want /voice?from=call", got)
	}
	if got := incomingCallNavigationTarget(platform.IncomingCall{
		Source:   "alarm",
		AlarmID:  "a1",
		Message:  "起床",
		Answered: false,
	}); !strings.HasPrefix(got, "/call?") || !strings.Contains(got, "alarmId=a1") {
		t.Fatalf("H5: unanswered call target = %q, want /call?...", got)
	}
}

func TestBlackScreenTieredClassificationN8(t *testing.T) {
	// Category 1: FLAG_SECURE / DRM black screens -> MUST reject as black_screen.
	pureBlack := image.NewRGBA(image.Rect(0, 0, 360, 780))
	for y := 0; y < 780; y++ {
		for x := 0; x < 360; x++ {
			pureBlack.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
		}
	}
	if !isLikelyBlackImage(pureBlack) {
		t.Fatal("N8: pure black FLAG_SECURE frame must be detected as black_screen")
	}

	barsBlack := makeBlackWithBrightSystemBarsJPEGBytes(t, 360, 780)
	var scErr *host.ScreenCaptureError
	barsJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(barsBlack),
		ForegroundPackage: "com.ss.android.ugc.aweme",
	})
	if _, err := decodeAndVerifyMobileCapture(barsJSON, host.ScreenCaptureRequest{}); !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrBlackScreen {
		t.Fatalf("N8: FLAG_SECURE black with bright bars err = %v, want black_screen", err)
	}

	// Category 2: Very dark real video / OLED dark page -> MUST NOT be falsely rejected!
	veryDarkNight := image.NewRGBA(image.Rect(0, 0, 360, 780))
	for y := 0; y < 780; y++ {
		for x := 0; x < 360; x++ {
			// Dim cinema night scene with subtle nonzero RGB 6..18 gradient (no bright highlights).
			r := uint8(6 + (x*8)/360)
			g := uint8(7 + (y*8)/780)
			b := uint8(10 + ((x+y)*6)/(360+780))
			veryDarkNight.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	if isLikelyBlackImage(veryDarkNight) {
		t.Fatal("N8: very dark night video scene was falsely flagged as black_screen")
	}

	oledSparseText := image.NewRGBA(image.Rect(0, 0, 360, 780))
	for y := 0; y < 780; y++ {
		for x := 0; x < 360; x++ {
			// 98.5% pure black OLED background + sparse white text band (~1.5% pixels).
			if y >= 280 && y < 292 && x >= 40 && x < 320 {
				oledSparseText.SetRGBA(x, y, color.RGBA{R: 220, G: 220, B: 225, A: 255})
			} else {
				oledSparseText.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}
	if isLikelyBlackImage(oledSparseText) {
		t.Fatal("N8: OLED pure-black page with sparse text was falsely flagged as black_screen")
	}

	// Category 3: Normal colorful frame -> MUST be allowed.
	normalPNG := makeColorPNGBytes(t, 360, 780, false)
	normalJSON, _ := json.Marshal(androidHostScreenReply{
		OK:                true,
		ImageBase64:       base64.StdEncoding.EncodeToString(normalPNG),
		MIME:              "image/png",
		ForegroundPackage: "com.ss.android.ugc.aweme",
	})
	if res, err := decodeAndVerifyMobileCapture(normalJSON, host.ScreenCaptureRequest{}); err != nil || !res.OK {
		t.Fatalf("N8: normal video frame should pass, got res=%+v err=%v", res, err)
	}
}

func TestC12ScopeCleanupCancelsInFlightAndNonTimeoutErrorStopsSession(t *testing.T) {
	// 1. C12: Non-timeout callHost error MUST invoke screen.stopSession.
	var stopCalls atomic.Int32
	doneCh := make(chan error, 1)
	_ = startAndroidScreenCaptureWithCaller(func(method string, _ any, _ time.Duration, done func([]byte, error)) {
		if method == "screen.stopSession" {
			stopCalls.Add(1)
			done([]byte(`{"sessionActive":false}`), nil)
			return
		}
		if method == "screen.capture" {
			done(nil, errors.New("bridge transport disconnected"))
		}
	}, host.ScreenCaptureRequest{}, func(_ host.ScreenCaptureResult, err error) {
		doneCh <- err
	})
	if err := <-doneCh; err == nil {
		t.Fatal("expected non-timeout callHost error")
	}
	if got := stopCalls.Load(); got != 1 {
		t.Fatalf("C12: non-timeout callHost error stopSession calls = %d, want 1", got)
	}

	// 2. C12: Decode error (corrupt JSON even with sessionActive unknown) MUST invoke screen.stopSession.
	stopCalls.Store(0)
	_ = startAndroidScreenCaptureWithCaller(func(method string, _ any, _ time.Duration, done func([]byte, error)) {
		if method == "screen.stopSession" {
			stopCalls.Add(1)
			done([]byte(`{"sessionActive":false}`), nil)
			return
		}
		if method == "screen.capture" {
			done([]byte(`{invalid-json`), nil)
		}
	}, host.ScreenCaptureRequest{}, func(_ host.ScreenCaptureResult, err error) {
		doneCh <- err
	})
	if err := <-doneCh; err == nil {
		t.Fatal("expected decode error")
	}
	if got := stopCalls.Load(); got != 1 {
		t.Fatalf("C12: decode error stopSession calls = %d, want 1", got)
	}

	// 3. C12: Scope cleanup (Close) MUST cancel an in-flight capture AND unconditionally
	// call screen.stopSession even when sessionActive mirror was still false.
	stopCalls.Store(0)
	capStarted := make(chan struct{})
	capCancelled := make(chan struct{})
	ctrl := newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Supported: func() bool { return true },
		Enabled:   func() bool { return true },
		CallHost: func(method string, _ any, _ time.Duration, done func([]byte, error)) {
			if method == "screen.stopSession" {
				stopCalls.Add(1)
			}
			done([]byte(`{"sessionActive":false}`), nil)
		},
		CaptureScreen: func(ctx context.Context, _ host.ScreenCaptureRequest) (host.ScreenCaptureResult, error) {
			close(capStarted)
			<-ctx.Done()
			close(capCancelled)
			return host.ScreenCaptureResult{}, ctx.Err()
		},
	})
	lookDone := make(chan host.MobileLookLastResult, 1)
	go func() {
		lookDone <- ctrl.TriggerLookOnce(host.MobileScreenLookRequest{Source: "overlay"})
	}()
	<-capStarted
	// Note: ctrl.sessionActive is STILL false here while capture is in flight.
	ctrl.Close()
	select {
	case <-capCancelled:
	case <-time.After(time.Second):
		t.Fatal("C12: Scope cleanup did not cancel in-flight capture context")
	}
	<-lookDone
	if got := stopCalls.Load(); got < 1 {
		t.Fatalf("C12: Scope cleanup must unconditionally invoke screen.stopSession, got %d", got)
	}
}

func TestL0UnifiedMuteSemanticsAndLateReplyIdempotencyAndN1ToctouGoGuard(t *testing.T) {
	// 1. Unified mute semantics: overlay hidden + muted -> sends Silent=true notification (never dropped!).
	var sentNotifs []host.NotifyRequest
	var emittedEvents []map[string]any
	vwMutedHidden := newMobileVideoWatchController(mobileVideoWatchOptions{
		Supported: true,
		Config: func() config.VideoWatchConfig {
			return config.VideoWatchConfig{Enabled: true, Thresholds: []int{5, 15}}
		},
		IsOverlayVisible: func() bool { return false },
		IsOverlayMuted:   func() bool { return true },
		Notify: func(req host.NotifyRequest) (bool, error) {
			sentNotifs = append(sentNotifs, req)
			return true, nil
		},
		EmitEvent: func(ev string, data any) {
			if ev == "videoWatch.threshold" {
				if m, ok := data.(map[string]any); ok {
					emittedEvents = append(emittedEvents, m)
				}
			}
		},
	})
	vwMutedHidden.setLease(time.Hour)
	_, fired := vwMutedHidden.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{
			Permission:        "granted",
			CurrentPackage:    "com.ss.android.ugc.aweme",
			IsVideoApp:        true,
			ContinuousSeconds: 300,
			DayKey:            "2026-12-30",
		},
		ThresholdMinutes:  5,
		PackageName:       "com.ss.android.ugc.aweme",
		ContinuousMinutes: 5,
	})
	if !fired || len(sentNotifs) != 1 || !sentNotifs[0].Silent {
		t.Fatalf("muted hidden overlay must send Silent=true OS notification, fired=%v notifs=%+v", fired, sentNotifs)
	}
	if len(emittedEvents) != 1 || emittedEvents[0]["silent"] != true {
		t.Fatalf("expected videoWatch.threshold event with silent=true, got %+v", emittedEvents)
	}

	// Overlay hidden + unmuted -> sends Silent=false notification.
	sentNotifs = nil
	vwUnmutedHidden := newMobileVideoWatchController(mobileVideoWatchOptions{
		Supported:        true,
		Config:           func() config.VideoWatchConfig { return config.VideoWatchConfig{Enabled: true, Thresholds: []int{5}} },
		IsOverlayVisible: func() bool { return false },
		IsOverlayMuted:   func() bool { return false },
		Notify: func(req host.NotifyRequest) (bool, error) {
			sentNotifs = append(sentNotifs, req)
			return true, nil
		},
	})
	vwUnmutedHidden.setLease(time.Hour)
	_, fired = vwUnmutedHidden.HandleUsageThreshold(platform.UsageStatsThresholdEvent{
		UsageStatsSnapshot: platform.UsageStatsSnapshot{
			Permission:        "granted",
			CurrentPackage:    "com.ss.android.ugc.aweme",
			IsVideoApp:        true,
			ContinuousSeconds: 300,
			DayKey:            "2026-12-30",
		},
		ThresholdMinutes:  5,
		PackageName:       "com.ss.android.ugc.aweme",
		ContinuousMinutes: 5,
	})
	if !fired || len(sentNotifs) != 1 || sentNotifs[0].Silent {
		t.Fatalf("unmuted hidden overlay must send Silent=false OS notification, fired=%v notifs=%+v", fired, sentNotifs)
	}

	// 2. Late reply idempotency by requestId: duplicate late replies AND duplicate replies
	// after normal in-flight completion MUST only pop bubble and recordResult once.
	bubbleCalls := 0
	resultEvents := 0
	ctrl := newMobileScreenCommentaryController(mobileScreenCommentaryOptions{
		Supported: func() bool { return true },
		Enabled:   func() bool { return true },
		ShowOverlayBubble: func(string, string, string, time.Duration, bool, string) {
			bubbleCalls++
		},
		EmitEvent: func(ev string, _ any) {
			if ev == "screen.lookResult" {
				resultEvents++
			}
		},
	})
	// Late replies are valid only after a real, one-time foreground claim.
	ctrl.mu.Lock()
	ctrl.setPendingFrameLocked(host.PendingLookFrame{Pending: true, RequestID: "mlook-late-1"})
	ctrl.mu.Unlock()
	if f := ctrl.ConsumePendingLook(); !f.Pending || f.RequestID != "mlook-late-1" {
		t.Fatal("missing late reply fixture")
	}
	_ = ctrl.AckLook(host.MobileScreenLookAck{RequestID: "mlook-late-1", Status: "reply", Text: "迟到点评一次", Emotion: "happy"})
	_ = ctrl.AckLook(host.MobileScreenLookAck{RequestID: "mlook-late-1", Status: "reply", Text: "迟到点评重复", Emotion: "happy"})
	if bubbleCalls != 1 || resultEvents != 1 {
		t.Fatalf("late reply must be idempotent per requestId: bubbleCalls=%d resultEvents=%d, want 1/1", bubbleCalls, resultEvents)
	}
	// A distinct requestId still delivers normally.
	// Late replies are valid only after a real, one-time foreground claim.
	ctrl.mu.Lock()
	ctrl.setPendingFrameLocked(host.PendingLookFrame{Pending: true, RequestID: "mlook-late-2"})
	ctrl.mu.Unlock()
	if f := ctrl.ConsumePendingLook(); !f.Pending || f.RequestID != "mlook-late-2" {
		t.Fatal("missing late reply fixture")
	}
	_ = ctrl.AckLook(host.MobileScreenLookAck{RequestID: "mlook-late-2", Status: "reply", Text: "另一条点评", Emotion: "happy"})
	if bubbleCalls != 2 || resultEvents != 2 {
		t.Fatalf("distinct requestId late reply should still deliver: bubbleCalls=%d resultEvents=%d", bubbleCalls, resultEvents)
	}

	// 3. N1 Go defense-in-depth: if Kotlin reports live switched banking/WeChat/empty package,
	// Go rejects blocked_sensitive even if the frame itself is valid and non-black.
	colorPNG := makeColorPNGBytes(t, 360, 780, false)
	for _, pkg := range []string{"com.tencent.mm", "com.icbc", "com.eg.android.alipaygphone", ""} {
		raw, _ := json.Marshal(androidHostScreenReply{
			OK:                true,
			ImageBase64:       base64.StdEncoding.EncodeToString(colorPNG),
			MIME:              "image/png",
			ForegroundPackage: pkg,
		})
		var scErr *host.ScreenCaptureError
		if _, err := decodeAndVerifyMobileCapture(raw, host.ScreenCaptureRequest{}); !errors.As(err, &scErr) || scErr.Code != host.ScreenCaptureErrBlockedSensitive {
			t.Fatalf("N1 Go defense-in-depth: live pkg %q err = %v, want blocked_sensitive", pkg, err)
		}
	}
}

func TestStageLookOnlyCarriesTwoShortSummaries(t *testing.T) {
	req := host.MobileScreenLookRequest{Source: "stage", PreviousLooks: []string{"old", "  next\nline ", strings.Repeat("看", 100)}}
	got := stageLookPrompt("base", req)
	if strings.Contains(got, "old") || !strings.Contains(got, "next line") || !strings.HasSuffix(got, strings.Repeat("看", 80)) || strings.Contains(got, strings.Repeat("看", 81)) {
		t.Fatalf("unexpected prompt %q", got)
	}
	req.Source = "system"
	if stageLookPrompt("base", req) != "base" {
		t.Fatal("cross-surface context leak")
	}
	req.Source = "stage"
	req.PreviousLooks = []string{"secret DATA:IMAGE/png;base64,abc"}
	if stageLookPrompt("base", req) != "base" {
		t.Fatal("image in text memory")
	}
}
