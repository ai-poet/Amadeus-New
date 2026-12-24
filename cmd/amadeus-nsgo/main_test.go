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

	"github.com/nsgo-dev/nsgo/core"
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
		if !strings.Contains(out, "WARNING") || !strings.Contains(out, addr) {
			t.Errorf("warnIfExposed(%q) = %q, want a WARNING naming the address", addr, out)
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
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html></html>"), 0600); err != nil {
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
	root := newRoot("http://127.0.0.1:43210", "window.__init=1;")
	node := root(nil)
	wv, ok := node.(core.WebView)
	if !ok {
		t.Fatalf("root returned %T, want core.WebView", node)
	}
	if wv.Source.Src != "http://127.0.0.1:43210" {
		t.Fatalf("Source.Src = %q", wv.Source.Src)
	}
	if wv.Media != (core.WebMicrophone | core.WebCamera) {
		t.Fatalf("Media = %v, want microphone|camera", wv.Media)
	}
	if len(wv.AllowNavigation) != 2 || wv.AllowNavigation[0] != "127.0.0.1" || wv.AllowNavigation[1] != "localhost" {
		t.Fatalf("AllowNavigation = %v", wv.AllowNavigation)
	}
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

	t.Run("partial missing lists only absent libraries", func(t *testing.T) {
		libPresent = func(candidates ...string) bool {
			for _, c := range candidates {
				if strings.HasPrefix(c, "libgio-") {
					return true
				}
			}
			return false
		}
		err := desktopLibsCheck()
		if err == nil {
			t.Fatal("desktopLibsCheck() = nil, want error")
		}
		msg := err.Error()
		for _, want := range []string{"GTK 4", "WebKitGTK 6.0"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing %q", msg, want)
			}
		}
		if strings.Contains(msg, "GIO") {
			t.Errorf("error %q unexpectedly mentions present library GIO", msg)
		}
	})
}
