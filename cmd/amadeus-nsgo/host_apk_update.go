package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

// --- AppUpdateBackend ---

func (h *ScopeHost) CanInstallPackages() (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	if ops.canInstallPackages == nil {
		return false, nil
	}
	return postAndWait(h, h.timeout, "canInstallPackages timed out", func(ops *scopeOps, done func(bool)) {
		ops.canInstallPackages(done)
	})
}

func (h *ScopeHost) OpenInstallSettings() (bool, error) {
	ops, err := h.getOps()
	if err != nil {
		return false, err
	}
	if ops.openInstallSettings == nil {
		return false, nil
	}
	return postAndWait(h, h.timeout, "openInstallSettings timed out", func(ops *scopeOps, done func(bool)) {
		ops.openInstallSettings(done)
	})
}

func (h *ScopeHost) DownloadAndInstallAPK(downloadURL, md5Hex string, onProgress func(host.AppUpdateProgress)) error {
	ops, err := h.getOps()
	if err != nil {
		return err
	}
	if ops.installPackage == nil {
		return errors.New("APK installation is only supported on Android")
	}
	cacheRoot := os.TempDir()
	if ops.cacheDir != nil {
		chDir := make(chan string, 1)
		if ops.post(func() { chDir <- ops.cacheDir() }) {
			select {
			case d := <-chDir:
				if strings.TrimSpace(d) != "" {
					cacheRoot = d
				}
			case <-time.After(h.timeout):
			}
		}
	}
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return err
	}
	apkPath := filepath.Join(cacheRoot, "amadeus-update.apk")

	ctx, cancel := context.WithTimeout(context.Background(), interactiveCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download APK failed: HTTP %d", resp.StatusCode)
	}

	tmpPath := apkPath + ".part"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	hasher := md5.New()
	total := resp.ContentLength
	var written int64
	lastPct := -1
	buf := make([]byte, 32*1024)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				_ = f.Close()
				_ = os.Remove(tmpPath)
				return wErr
			}
			_, _ = hasher.Write(buf[:n])
			written += int64(n)
			if onProgress != nil {
				pct := 0
				if total > 0 {
					pct = int((written * 100) / total)
					if pct > 100 {
						pct = 100
					}
				}
				if pct != lastPct {
					lastPct = pct
					onProgress(host.AppUpdateProgress{Percent: pct, Bytes: written, Total: total})
				}
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return rErr
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if want := strings.ToLower(strings.TrimSpace(md5Hex)); want != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != want {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("APK MD5 mismatch: got %s want %s", got, want)
		}
	}
	if err := os.Rename(tmpPath, apkPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	type installRes struct {
		started bool
		err     error
	}
	ch := make(chan installRes, 1)
	if !ops.post(func() {
		ops.installPackage(apkPath, func(started bool, iErr error) {
			ch <- installRes{started: started, err: iErr}
		})
	}) {
		return errors.New("host scope disposed")
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if !r.started {
			return errors.New("system package installer did not start")
		}
		return nil
	case <-time.After(h.timeout):
		return errors.New("installPackage timed out")
	}
}
