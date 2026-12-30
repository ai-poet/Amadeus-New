package main

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/appserver"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

// 4s 等待在测试里太久：用 hostPickAnswerWait 变量替代 const，测试里缩到 20ms。
func TestPickImagesReportsNoFileChooserWhenChooserNeverAnswers(t *testing.T) {
	oldWait := hostPickAnswerWait
	hostPickAnswerWait = 20 * time.Millisecond
	defer func() { hostPickAnswerWait = oldWait }()

	sh := newScopeHost(nil)
	store := appserver.NewPickedStore()
	defer store.Close()
	sh.SetPickedStore(store)

	var pickCalls atomic.Int32
	var silent atomic.Bool
	sh.Attach(scopeOps{
		post:                   func(fn func()) bool { go fn(); return true },
		notificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:       func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		requestPermission:      func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		pickImages: func(_ core.PickOptions, _ func([]core.PickedFile)) {
			// 选择器"打开了"却永远不回应（Linux 无 portal / 无 GTK schema 时
			// GtkFileDialog 根本不显示，也不回调）。
			pickCalls.Add(1)
		},
		pickImagesSilent: func() bool { return silent.Load() },
		notePickSilent:   func() { silent.Store(true) },
	})

	start := time.Now()
	imgs, err := sh.PickImages(host.PickImagesRequest{Multiple: false})
	if err == nil {
		t.Fatalf("PickImages = %+v, want no-file-chooser error", imgs)
	}
	if !strings.HasPrefix(err.Error(), "no file chooser") {
		t.Fatalf("error = %q, want no file chooser wording", err.Error())
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("PickImages waited %v, want bounded by hostPickAnswerWait", elapsed)
	}
	if got := pickCalls.Load(); got != 1 {
		t.Fatalf("pickImages called %d times, want 1", got)
	}

	// The next attempt must short-circuit without posting another picker.
	if _, err := sh.PickImages(host.PickImagesRequest{Multiple: false}); err == nil || !strings.HasPrefix(err.Error(), "no file chooser") {
		t.Fatalf("second PickImages error = %v, want no file chooser", err)
	}
	if got := pickCalls.Load(); got != 1 {
		t.Fatalf("silent picker was retried (%d calls), want short-circuit", got)
	}
}

func TestPickImagesAndFilesOnAndroidDoNotHit4sTimeoutOrPermanentLatch(t *testing.T) {
	oldWait := hostPickAnswerWait
	oldOS := hostPickTargetOS
	hostPickAnswerWait = 20 * time.Millisecond
	hostPickTargetOS = func() string { return "android" }
	defer func() {
		hostPickAnswerWait = oldWait
		hostPickTargetOS = oldOS
	}()

	sh := newScopeHost(nil)
	store := appserver.NewPickedStore()
	defer store.Close()
	sh.SetPickedStore(store)

	var notedSilent atomic.Bool
	sh.Attach(scopeOps{
		post:                   func(fn func()) bool { go fn(); return true },
		notificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:       func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		pickImages: func(_ core.PickOptions, done func([]core.PickedFile)) {
			// User browses gallery longer than Linux's 4s probe window.
			time.Sleep(60 * time.Millisecond)
			done([]core.PickedFile{{Name: "photo.jpg", MIME: "image/jpeg", Data: []byte("JPEGDATA")}})
		},
		pickFiles: func(_ core.PickFilesOptions, done func([]core.File, error)) {
			time.Sleep(60 * time.Millisecond)
			done([]core.File{{Name: "doc.txt", MIME: "text/plain", Path: "/tmp/doc.txt", Size: 4}}, nil)
		},
		pickImagesSilent: func() bool { return true }, // Must be ignored on non-Linux.
		notePickSilent:   func() { notedSilent.Store(true) },
	})

	imgs, err := sh.PickImages(host.PickImagesRequest{Multiple: false})
	if err != nil || len(imgs) != 1 || imgs[0].Name != "photo.jpg" {
		t.Fatalf("H7: Android PickImages failed: imgs=%+v err=%v", imgs, err)
	}
	files, err := sh.PickFiles(host.PickFilesRequest{Multiple: false})
	if err != nil || len(files) != 1 || files[0].Name != "doc.txt" {
		t.Fatalf("H7: Android PickFiles failed: files=%+v err=%v", files, err)
	}
	if notedSilent.Load() {
		t.Fatal("H7: non-Linux picker must never latch pickSilence")
	}
}

func TestLinuxPickerLateCallbackClearsSilenceLatch(t *testing.T) {
	oldWait := hostPickAnswerWait
	oldOS := hostPickTargetOS
	hostPickAnswerWait = 25 * time.Millisecond
	hostPickTargetOS = func() string { return "linux" }
	defer func() {
		hostPickAnswerWait = oldWait
		hostPickTargetOS = oldOS
	}()

	sh := newScopeHost(nil)
	store := appserver.NewPickedStore()
	defer store.Close()
	sh.SetPickedStore(store)

	silence := &pickSilence{}
	var callNum atomic.Int32
	lateDone := make(chan struct{})
	sh.Attach(scopeOps{
		post:                   func(fn func()) bool { go fn(); return true },
		notificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:       func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		pickImages: func(_ core.PickOptions, done func([]core.PickedFile)) {
			if callNum.Add(1) == 1 {
				// First call exceeds 25ms probe then answers late.
				time.Sleep(60 * time.Millisecond)
				done([]core.PickedFile{})
				close(lateDone)
				return
			}
			done([]core.PickedFile{{Name: "ok.png", MIME: "image/png", Data: []byte("PNG")}})
		},
		pickImagesSilent: silence.silent,
		notePickSilent:   silence.note,
		clearPickSilent:  silence.clear,
	})

	if _, err := sh.PickImages(host.PickImagesRequest{}); err == nil {
		t.Fatal("expected initial Linux probe timeout")
	}
	<-lateDone
	if silence.silent() {
		t.Fatal("H7: late picker callback must clear pickSilence latch")
	}
	imgs, err := sh.PickImages(host.PickImagesRequest{})
	if err != nil || len(imgs) != 1 {
		t.Fatalf("H7: retry after late callback should succeed: imgs=%+v err=%v", imgs, err)
	}
}

func TestPermissionRequestUsesInteractiveTimeoutAndBridgeScriptBudgets(t *testing.T) {
	oldPermWait := hostPermissionWait
	hostPermissionWait = 250 * time.Millisecond
	defer func() { hostPermissionWait = oldPermWait }()

	sh := newScopeHost(nil)
	// Shrink uiCallTimeout on the instance to prove RequestPermission / RequestNotificationPermission
	// do NOT fail at uiCallTimeout (5s in prod, 20ms here) while waiting for the user to tap Allow.
	sh.timeout = 20 * time.Millisecond
	sh.Attach(scopeOps{
		post:                   func(fn func()) bool { go fn(); return true },
		notificationPermission: func(done func(core.NotificationPermission)) { done(core.NotificationsGranted) },
		permissionStatus:       func(_ core.Permission, done func(core.PermissionStatus)) { done(core.PermissionGranted) },
		requestPermission: func(_ core.Permission, done func(core.PermissionStatus)) {
			time.Sleep(60 * time.Millisecond)
			done(core.PermissionGranted)
		},
		requestNotificationPermission: func(done func(core.NotificationPermission)) {
			time.Sleep(60 * time.Millisecond)
			done(core.NotificationsGranted)
		},
	})

	if st, err := sh.RequestPermission("microphone"); err != nil || st != "granted" {
		t.Fatalf("M12: RequestPermission = (%q, %v), want (granted, nil)", st, err)
	}
	if st, err := sh.RequestNotificationPermission(); err != nil || st != "granted" {
		t.Fatalf("M12: RequestNotificationPermission = (%q, %v), want (granted, nil)", st, err)
	}

	script := NativeBridgeScript(BridgeScriptOptions{
		Version:     1,
		Platform:    "android",
		AndroidHost: true,
	})
	if !strings.Contains(script, `"permission.request"`) || !strings.Contains(script, `"notification.request"`) || !strings.Contains(script, "150000") {
		t.Fatal("M12: bridge_script.go must grant permission.request and notification.request a 150s JS timeout")
	}
	if !strings.Contains(script, `op==="screen.lookOnce"?105000`) {
		t.Fatal("L9: bridge_script.go should grant screen.lookOnce a 105s JS timeout (> Go worst-case budget)")
	}
}
