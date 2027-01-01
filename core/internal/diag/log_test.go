package diag

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const marker = "SECRET_MARKER_12345"

func capture(t *testing.T, s *Store) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	SetOutput(&buf)
	SetStore(s)
	SetBuild("2.0.0-alpha_6+205")
	SetPlatformClass("android")
	t.Cleanup(func() {
		SetStore(nil)
		SetOutput(nil)
		SetBuild("")
		SetPlatformClass("")
		if s != nil {
			_ = s.Clear()
		}
	})
	return &buf
}

type sensitiveArg struct{ called bool }

func (a *sensitiveArg) String() string { a.called = true; return marker }

func TestLegacyRedaction(t *testing.T) {
	s := NewStore(t.TempDir())
	out := capture(t, s)
	if err := s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	arg := new(sensitiveArg)
	Debugf(marker+"%v", arg)
	Infof(marker+"%v", arg)
	if out.Len() != 0 || len(export(t, s)) != 0 {
		t.Fatal("legacy info/debug enabled by default")
	}
	Warnf(marker+"%v %s", arg, "https://example.invalid/?token="+marker)
	if got := out.String(); got != "WARNING {\"build\":\"2.0.0-alpha_6+205\",\"platformClass\":\"android\",\"phase\":\"legacy\",\"reason\":\"warn\"}\n" {
		t.Fatalf("legacy warning %q", got)
	}
	old := slog.SetLogLoggerLevel(slog.LevelDebug)
	t.Cleanup(func() { slog.SetLogLoggerLevel(old) })
	Debugf(marker+"%v", arg)
	Infof(marker+"%v", arg)
	Warnf(marker+"%v", arg)
	Warn("com.example.app", marker)
	SetBuild("/private/" + marker)
	SetPlatformClass("android\n" + marker)
	Warn("session\n"+marker, "https://"+marker)
	Crash("boot", "panic")
	if arg.called || !strings.Contains(out.String(), `DEBUG {"build"`) || !strings.Contains(out.String(), `{"build":"unknown","platformClass":"unknown","phase":"unknown","reason":"unknown"}`) || !strings.HasSuffix(out.String(), "CRASH {\"phase\":\"boot\",\"reason\":\"panic\"}\n") {
		t.Fatalf("unexpected records %q", out)
	}
	disk, err := os.ReadFile(filepath.Join(s.dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Preview(100)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{out.Bytes(), disk, preview, export(t, s)} {
		if len(b) == 0 || bytes.Contains(b, []byte(marker)) || bytes.Contains(b, []byte("com.example")) || bytes.Count(b, []byte{10}) != 7 {
			t.Fatalf("unexpected diagnostics %q", b)
		}
	}
}

func TestWhitelistAndBuckets(t *testing.T) {
	for _, p := range []string{"android", "ios", "windows", "macos", "linux", "web", "unknown"} {
		if safePlatform(p) != p {
			t.Error(p)
		}
	}
	for _, b := range []string{"", "a b", "123\n", "foo/bar", strings.Repeat("a", 49)} {
		if safeBuild(b) != "unknown" {
			t.Errorf("build %q", b)
		}
	}
	if b := strings.Repeat("1", 48); safeBuild(b) != b {
		t.Fatal("48-byte build rejected")
	}
	for _, v := range []string{"", "-bad", "android.app", "私密", marker, "a\nb", "token", strings.Repeat("x", 49)} {
		if safePhase(v) != "unknown" || safeReason(v) != "unknown" {
			t.Error(v)
		}
	}
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{-1, ""}, {0, "lt10ms"}, {10*time.Millisecond - 1, "lt10ms"}, {10 * time.Millisecond, "lt100ms"},
		{100 * time.Millisecond, "lt500ms"}, {500 * time.Millisecond, "lt1s"}, {time.Second, "lt5s"}, {5 * time.Second, "ge5s"},
	} {
		if got := bucket(tc.d); got != tc.want {
			t.Errorf("%v -> %s", tc.d, got)
		}
	}
	for err, want := range map[error]string{context.Canceled: "cancelled", context.DeadlineExceeded: "timeout", io.ErrUnexpectedEOF: "closed", os.ErrPermission: "permission_denied", errors.New(marker): "error"} {
		if got := ReasonOf(fmt.Errorf(marker+": %w", err)); got != want {
			t.Errorf("classification %q", got)
		}
	}
}
