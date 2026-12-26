package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMain(m *testing.M) {
	nsgotest.Main(m)
}

func TestNativeAppShellBootsCleanly(t *testing.T) {
	app := nsgotest.StartApp(t, makeApp(appOptions{
		NoTray:          true,
		SkipBoot:        true,
		SkipAutoConnect: true,
	}), nsgotest.Size(430, 900), nsgotest.AssetReader(func(_ context.Context, path string, _ func(loaded, total int64)) ([]byte, error) {
		clean := strings.TrimPrefix(path, "asset:")
		return os.ReadFile(filepath.Join("resources", filepath.FromSlash(clean)))
	}))

	app.WaitFor("id:am-app-shell", 2*time.Second)
	app.WaitFor("id:am-screen-stage", 2*time.Second)
	app.WaitFor("id:am-stage-canvas", 2*time.Second)

	// Exercise the real app shell end-to-end: open drawer, jump to Settings, go back.
	app.Press("id:am-stage-menu")
	app.WaitFor("id:am-nav-drawer", 2*time.Second)
	app.Press("id:am-nav-settings")
	app.WaitFor("text:系统与双后端连接", 2*time.Second)
	app.Press("id:am-header-back")
	app.WaitFor("id:am-screen-stage", 2*time.Second)
}

func TestDesktopLibsCheck(t *testing.T) {
	orig := libPresent
	t.Cleanup(func() { libPresent = orig })

	t.Run("all present", func(t *testing.T) {
		libPresent = func(candidates ...string) bool { return true }
		if err := desktopLibsCheck(); err != nil {
			t.Fatalf("desktopLibsCheck() = %v, want nil", err)
		}
	})

	if runtime.GOOS != "linux" {
		return
	}

	t.Run("all missing", func(t *testing.T) {
		libPresent = func(candidates ...string) bool { return false }
		err := desktopLibsCheck()
		if err == nil {
			t.Fatal("desktopLibsCheck() = nil, want error")
		}
		msg := err.Error()
		for _, want := range []string{"GTK 4", "GIO", "libgtk-4-1"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
		if strings.Contains(msg, "WebKitGTK") {
			t.Errorf("pure-native NSGo app should no longer require WebKitGTK: %q", msg)
		}
	})
}
