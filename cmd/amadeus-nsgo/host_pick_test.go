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
