package main

import (
	"bytes"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestWarnIfExposed(t *testing.T) {
	capture := func(addr string) string {
		var buf bytes.Buffer
		prevOut, prevFlags := log.Writer(), log.Flags()
		log.SetOutput(&buf)
		log.SetFlags(0)
		defer func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) }()
		warnIfExposed(addr)
		return buf.String()
	}
	for _, addr := range []string{"127.0.0.1:0", "127.0.0.1:8080", "[::1]:8080", "localhost:8080", "127.0.0.2:1"} {
		if out := capture(addr); out != "" {
			t.Errorf("warnIfExposed(%q) logged %q, want no warning for loopback", addr, out)
		}
	}
	for _, addr := range []string{"0.0.0.0:8080", ":8080", "192.168.1.5:8080", "[::]:8080", "example.local:8080", "192.168.1.5"} {
		out := capture(addr)
		reason := "unauthenticated_non_loopback"
		if addr == ":8080" {
			reason = "unauthenticated_all_interfaces"
		}
		if !strings.HasPrefix(out, "WARNING ") || !strings.Contains(out, `"phase":"boot","reason":"`+reason+`"`) || strings.Contains(out, addr) {
			t.Errorf("warnIfExposed(%q) = %q, want redacted WARNING with reason %s", addr, out, reason)
		}
	}
}

func TestResolveWebFS(t *testing.T) {
	embedded, err := resolveWebFS("")
	if err != nil {
		t.Fatalf("resolveWebFS embedded: %v", err)
	}
	if _, err := fs.Stat(embedded, "index.html"); err != nil {
		t.Fatalf("embedded index.html missing: %v", err)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	custom, err := resolveWebFS(dir)
	if err != nil {
		t.Fatalf("resolveWebFS custom: %v", err)
	}
	if _, err := fs.Stat(custom, "index.html"); err != nil {
		t.Fatalf("custom index.html missing: %v", err)
	}
}

func TestNewRootWebViewConfig(t *testing.T) {
	root := newRoot("http://127.0.0.1:43210", "window.__init=1;", withWebViewMessageOrigins([]string{"http://127.0.0.1:43210"}))
	node := root(nil)
	wv, ok := node.(core.WebView)
	if !ok {
		t.Fatalf("desktop root returned %T, want core.WebView", node)
	}
	if wv.Style.Width != core.Pct(100) || wv.Style.Height != core.Pct(100) {
		t.Fatalf("WebView size = (%v, %v), want (100%%, 100%%)", wv.Style.Width, wv.Style.Height)
	}
	if wv.Source.Src != "http://127.0.0.1:43210" {
		t.Fatalf("Source.Src = %q", wv.Source.Src)
	}
	if wv.InjectedJavaScriptBeforeContent != "window.__init=1;" {
		t.Fatalf("InjectedJavaScriptBeforeContent = %q", wv.InjectedJavaScriptBeforeContent)
	}
	if wv.Media != (core.WebMicrophone | core.WebCamera) {
		t.Fatalf("Media = %v, want microphone|camera", wv.Media)
	}
	if !wv.PreserveState {
		t.Fatal("PreserveState should be true for Android Activity recreation safety")
	}
	if len(wv.MessageOrigins) != 1 || wv.MessageOrigins[0] != "http://127.0.0.1:43210" {
		t.Fatalf("MessageOrigins = %v", wv.MessageOrigins)
	}

	t.Run("with file drop", func(t *testing.T) {
		var dropped, entered, left bool
		dropRoot := newRoot(
			"http://127.0.0.1:43210",
			"",
			withWebViewFileDrop(
				func([]string) { dropped = true },
				func() { entered = true },
				func() { left = true },
			),
		)
		v, ok := dropRoot(nil).(core.View)
		if !ok {
			t.Fatalf("root with file drop returned %T, want core.View", dropRoot(nil))
		}
		if v.Style.PaddingEnv.Bottom != core.EnvNone {
			t.Fatalf("PaddingEnv.Bottom = %v, want no desktop keyboard inset", v.Style.PaddingEnv.Bottom)
		}
		if v.OnFileDrop == nil || v.OnFileDragEnter == nil || v.OnFileDragLeave == nil {
			t.Fatal("expected all file drop callbacks on root core.View")
		}
		v.OnFileDrop(nil)
		v.OnFileDragEnter()
		v.OnFileDragLeave()
		if !dropped || !entered || !left {
			t.Fatalf("callbacks invoked = (%v, %v, %v), want all true", dropped, entered, left)
		}
		if len(v.Children) != 1 {
			t.Fatalf("children = %d, want 1", len(v.Children))
		}
		if _, ok := v.Children[0].(core.WebView); !ok {
			t.Fatalf("child = %T, want core.WebView", v.Children[0])
		}
	})
}

func TestNewRootKeyboardInsetLayout(t *testing.T) {
	readBounds := func(app *nsgotest.App, ref *core.Ref) core.Bounds {
		t.Helper()
		var got core.Bounds
		var ok bool
		app.Post(func() {
			got, ok = ref.Bounds()
		})
		app.Settle()
		if !ok {
			t.Fatal("WebView ref.Bounds() returned ok=false")
		}
		return got
	}

	t.Run("android keyboard shrinks and restores webview", func(t *testing.T) {
		ref := &core.Ref{}
		app := nsgotest.Start(
			t,
			newRoot("http://127.0.0.1:43210", "", withWebViewRef(ref)),
			nsgotest.Size(400, 800),
			nsgotest.Environment(core.Environment{OS: core.OSAndroid}),
		)
		app.Settle()

		wantFull := core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 400, Height: 800}}
		if got := readBounds(app, ref); got != wantFull {
			t.Fatalf("initial WebView bounds = %+v, want %+v", got, wantFull)
		}

		app.LayoutAnimation = nil
		app.SetEnvironment(core.Environment{
			OS:               core.OSAndroid,
			KeyboardHeight:   300,
			KeyboardDuration: 250 * time.Millisecond,
		})
		app.Settle()

		wantShrunk := core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 400, Height: 500}}
		if got := readBounds(app, ref); got != wantShrunk {
			t.Fatalf("WebView bounds with keyboard = %+v, want %+v", got, wantShrunk)
		}
		if a := app.LayoutAnimation; a == nil || a.Update == nil || a.Update.Curve != core.LayoutKeyboard || a.Update.Duration != 250*time.Millisecond {
			t.Fatalf("LayoutAnimation = %+v, want LayoutKeyboard with 250ms duration", a)
		}

		app.SetEnvironment(core.Environment{
			OS:               core.OSAndroid,
			KeyboardHeight:   0,
			KeyboardDuration: 200 * time.Millisecond,
		})
		app.Settle()

		if got := readBounds(app, ref); got != wantFull {
			t.Fatalf("WebView bounds after keyboard dismissed = %+v, want %+v", got, wantFull)
		}
	})

	t.Run("android IME includes navigation area and fills under status bar", func(t *testing.T) {
		ref := &core.Ref{}
		env := core.Environment{OS: core.OSAndroid, SafeArea: core.Edges{Top: 30, Bottom: 24, Left: 12}}
		app := nsgotest.Start(t, newRoot("about:blank", "", withWebViewRef(ref)), nsgotest.Size(400, 800), nsgotest.Environment(env))
		app.Settle()
		web := app.Find("id:amadeus-webview")
		if !web.Web.BackForwardGestures {
			t.Fatal("mobile WebView must keep navigation gestures")
		}
		// The top/left/right safe insets are NOT outer padding any more: the
		// WebView extends edge-to-edge under the transparent status bar (no
		// black band), and the top inset is handed to CSS via --am-safe-top.
		if !strings.Contains(web.Web.InjectedJavaScriptBeforeContent, "--am-safe-top") ||
			!strings.Contains(web.Web.InjectedJavaScriptBeforeContent, "30px") {
			t.Fatalf("expected Android safe-top CSS bridge in injected JS, got %q", web.Web.InjectedJavaScriptBeforeContent)
		}
		for _, height := range []core.Points{0, 16, 300, 355, 210, 0} {
			env.KeyboardHeight = height
			app.SetEnvironment(env)
			app.Settle()
			if app.Find("id:amadeus-webview").ID != web.ID {
				t.Fatalf("IME %v recreated the WebView", height)
			}
			want := core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 400, Height: 800 - max(height, 24)}}
			if got := readBounds(app, ref); got != want {
				t.Fatalf("IME %v: WebView bounds = %+v, want %+v", height, got, want)
			}
		}
	})

	t.Run("ios uses keyboard inset", func(t *testing.T) {
		ref := &core.Ref{}
		app := nsgotest.Start(t, newRoot("about:blank", "", withWebViewRef(ref)), nsgotest.Size(400, 800),
			nsgotest.Environment(core.Environment{OS: core.OSIOS, KeyboardHeight: 280}))
		app.Settle()
		if got := readBounds(app, ref); got.Size.Height != 520 {
			t.Fatalf("WebView bounds = %+v, want height 520", got)
		}
	})

	t.Run("desktop without keyboard stays full window", func(t *testing.T) {
		ref := &core.Ref{}
		app := nsgotest.Start(
			t,
			newRoot("http://127.0.0.1:43210", "", withWebViewRef(ref)),
			nsgotest.Size(1080, 720),
			nsgotest.Environment(core.Environment{OS: core.OSMacOS}),
		)
		app.Settle()

		want := core.Bounds{Origin: core.Point{X: 0, Y: 0}, Size: core.Size{Width: 1080, Height: 720}}
		if got := readBounds(app, ref); got != want {
			t.Fatalf("desktop WebView bounds = %+v, want %+v", got, want)
		}
	})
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
		for _, want := range []string{"GTK 4", "GIO", "WebKitGTK 6.0", "libgtk-4-1", "libwebkitgtk-6.0-4"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
	})
}
