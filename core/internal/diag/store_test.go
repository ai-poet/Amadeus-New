package diag

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func export(t *testing.T, s *Store) []byte {
	t.Helper()
	b, err := s.Export()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStoreConsentClearAndRestart(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	capture(t, s)
	Warn("proxy", "error")
	if s.Enabled() {
		t.Fatal("enabled by default")
	}
	if _, err := os.Stat(s.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected directory", err)
	}
	if err := s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty store created files", err)
	}
	Timing("omni", "connected", 432*time.Millisecond)
	Crash("boot", "startup_failed")
	lines := bytes.Split(bytes.TrimSpace(export(t, s)), []byte{'\n'})
	if len(lines) != 2 {
		t.Fatalf("unexpected records %q", lines)
	}
	var fields map[string]any
	if json.Unmarshal(lines[0], &fields) != nil || len(fields) != 6 || fields["latencyBucket"] != "lt500ms" || fields["build"] != "2.0.0-alpha_6+205" || fields["platformClass"] != "android" || fields["phase"] != "omni" || fields["reason"] != "connected" || fields["ts"] == nil {
		t.Fatalf("fields %v", fields)
	}
	fields = nil
	if json.Unmarshal(lines[1], &fields) != nil || len(fields) != 3 || fields["phase"] != "boot" || fields["reason"] != "startup_failed" || fields["ts"] == nil {
		t.Fatalf("crash fields %v", fields)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	Warn("proxy", "timeout")
	if s.Enabled() || len(export(t, s)) != 0 {
		t.Fatal("clear did not revoke collection")
	}
	if _, err := os.Stat(filepath.Join(s.dir, fileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file survived clear", err)
	}
	restarted := NewStore(root)
	SetStore(restarted)
	if restarted.Enabled() || len(export(t, restarted)) != 0 {
		t.Fatal("cleared events reappeared")
	}
	if err := restarted.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	Warn("boot", "port_busy")
	b := export(t, restarted)
	if bytes.Count(b, []byte{'\n'}) != 1 || !bytes.Contains(b, []byte("port_busy")) {
		t.Fatalf("backfill %q", b)
	}
	if err := restarted.SetEnabled(false); err != nil || restarted.Enabled() || len(export(t, restarted)) > 0 {
		t.Fatal("revocation", err)
	}
}

func TestStorePrunesUntrustedFile(t *testing.T) {
	s := NewStore(t.TempDir())
	capture(t, s)
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(s.dir, fileName)
	input := fmt.Sprintf(`{"ts":%d,"build":"205","platformClass":"web","phase":"session","reason":"timeout","message":"%s","stack":["%s"],"latencyBucket":"432ms"}
{"ts":%d,"phase":"com.example.app","reason":"%s","build":"/%s","platformClass":"%s"}
%s
{"ts":123`, time.Now().UnixMilli(), marker, marker, time.Now().UnixMilli(), marker, marker, marker, marker)
	if err := os.WriteFile(p, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	b := export(t, s)
	disk, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(b, disk) || bytes.Count(b, []byte{'\n'}) != 2 {
		t.Fatalf("disk %q, err %v", disk, err)
	}
	for _, unsafe := range []string{marker, "message", "stack", "latencyBucket", "432ms", "com.example.app"} {
		if bytes.Contains(b, []byte(unsafe)) {
			t.Fatalf("untrusted data in export %q", b)
		}
	}
	if !bytes.Contains(b, []byte(`"reason":"timeout"`)) || !bytes.Contains(b, []byte(`"phase":"unknown","reason":"unknown"`)) {
		t.Fatal(string(b))
	}
}

func TestStoreSevenDays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewStore(t.TempDir())
		capture(t, s)
		if err := s.SetEnabled(true); err != nil {
			t.Fatal(err)
		}
		Warn("proxy", "timeout")
		time.Sleep(time.Hour)
		Warn("proxy", "closed")
		time.Sleep(7*24*time.Hour - time.Hour - time.Millisecond)
		if b := export(t, s); bytes.Count(b, []byte{'\n'}) != 2 {
			t.Fatalf("premature eviction %q", b)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		p := filepath.Join(s.dir, fileName)
		b, err := os.ReadFile(p)
		if err != nil || bytes.Contains(b, []byte("timeout")) || !bytes.Contains(b, []byte("closed")) {
			t.Fatalf("idle expiry %q %v", b, err)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("last event not removed", err)
		}
	})
}

func TestStoreByteBoundaryAndPreview(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	sample := record{Timestamp: now.UnixMilli(), Phase: "boot", Reason: "panic"}
	line := sample.line()
	s := newStore(t.TempDir(), clock, len(line)*2)
	capture(t, s)
	if err := s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	Crash("boot", "error")
	Crash("boot", "panic")
	if len(export(t, s)) != 2*len(line) {
		t.Fatal("limit not inclusive")
	}
	Crash("boot", "panic")
	if !bytes.Equal(export(t, s), bytes.Repeat(line, 2)) {
		t.Fatal("wrong record evicted")
	}
	now = now.Add(7 * 24 * time.Hour)
	Crash("ws", "timeout")
	if b := export(t, s); bytes.Contains(b, []byte("panic")) || !bytes.Contains(b, []byte("timeout")) {
		t.Fatalf("expiry on append %q", b)
	}

	const capBytes = 2 * 1024 * 1024
	big := newStore(t.TempDir(), clock, capBytes+1)
	capture(t, big)
	if err := big.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	Crash("boot", "error")
	sample.Timestamp = now.UnixMilli()
	sample.Build = strings.Repeat("1", 48)
	sample.Platform = "windows"
	sample.Reason = "unauthenticated_non_loopback"
	sample.Latency = "lt100ms"
	row := sample.line()
	path := filepath.Join(big.dir, fileName)
	n := (capBytes - len(line)) / len(row)
	initial := append(record{Timestamp: now.UnixMilli(), Phase: "boot", Reason: "error"}.line(), bytes.Repeat(row, n)...)
	if err := os.WriteFile(path, initial, 0600); err != nil {
		t.Fatal(err)
	}
	big.append(sample)
	disk, err := os.ReadFile(path)
	if err != nil || len(disk) > capBytes || len(disk) < capBytes-len(row) || bytes.Contains(disk, []byte("error")) || !bytes.Equal(disk, export(t, big)) {
		t.Fatalf("2MiB eviction size=%d err=%v", len(disk), err)
	}
	preview, err := big.Preview(10000)
	if err != nil || len(preview) == 0 || len(preview) > 32<<10 || bytes.Count(preview, []byte{'\n'}) > 200 || !bytes.HasSuffix(disk, preview) {
		t.Fatalf("preview size=%d err=%v", len(preview), err)
	}
	last, err := big.Preview(1)
	if err != nil || !bytes.Equal(last, row) {
		t.Fatal("last line", err)
	}
	if b, err := big.Preview(0); err != nil || len(b) != 0 {
		t.Fatal("zero preview", err)
	}
}

func TestStoreIOFailureAndConcurrentRevocation(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), marker)
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(blocked)
	out := capture(t, s)
	if err := s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	Warn("session", "timeout")
	if !strings.Contains(out.String(), "timeout") || strings.Contains(out.String(), marker) {
		t.Fatal(out)
	}
	if err := s.Clear(); err == nil || s.Enabled() {
		t.Fatal("failed delete did not revoke")
	}
	s = NewStore(t.TempDir())
	capture(t, s)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for range 30 {
				switch i {
				case 0:
					_ = s.SetEnabled(true)
				case 1:
					_ = s.Clear()
				case 2:
					_, _ = s.Preview(3)
				case 3:
					SetBuild("205")
					SetPlatformClass("linux")
				default:
					Warn("session", "timeout")
				}
			}
		})
	}
	wg.Wait()
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	Warn("session", "timeout")
	if len(export(t, s)) != 0 {
		t.Fatal("event after clear")
	}
}
