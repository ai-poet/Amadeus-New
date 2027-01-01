package main

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/diag"
)

type bootStage string

const (
	bootFlags   bootStage = "flags"
	bootLibs    bootStage = "desktop_libs"
	bootWebFS   bootStage = "web_fs"
	bootConfig  bootStage = "config"
	bootServer  bootStage = "appserver"
	bootCreate  bootStage = "webview_create"
	bootFrame   bootStage = "webview_first_frame"
	bootRunning bootStage = "running"
	bootMarker            = "boot-stage.json"
)

type bootRecord struct {
	Stage  bootStage `json:"stage"`
	Reason string    `json:"reason,omitempty"`
}

func (r bootRecord) valid() bool {
	switch r.Stage {
	case bootFlags, bootLibs, bootWebFS, bootConfig, bootServer, bootCreate, bootFrame, bootRunning:
	default:
		return false
	}
	switch r.Reason {
	case "", "resume_after_crash", "recovery_page", "startup_failed", "desktop_libs_missing", "panic":
		return true
	}
	return false
}

// This is an installation-local liveness marker, never a source of identity,
// navigation or session state. Keep the lock inode across clean shutdowns.
type bootJournal struct {
	mu                     sync.Mutex
	root                   *os.Root
	writer                 *os.File
	last                   bootRecord
	marker                 string
	resume, repeated, busy bool
}

func hostStateDir(dataRoot string) string {
	if dataRoot == "" && !isMobileOS() {
		if path, err := (config.LocalConfigProvider{}).ResolvedPath(); err == nil {
			return filepath.Dir(path)
		}
	}
	return dataRoot
}

func beginBoot(dir string) *bootJournal {
	j := &bootJournal{marker: bootMarker}
	if dir == "" || os.MkdirAll(dir, 0700) != nil {
		return j
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return j
	}
	if info, err := root.Lstat("boot.lock"); err == nil && !info.Mode().IsRegular() {
		root.Close()
		return j
	}
	f, err := root.OpenFile("boot.lock", os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		root.Close()
		return j
	}
	if err := lockBootWriter(f); err != nil {
		f.Close()
		root.Close()
		j.busy = bootLockBusy(err)
		return j
	}
	j.root, j.writer = root, f
	j.readPrevious()
	j.stage(bootFlags)
	return j
}

func (j *bootJournal) readPrevious() {
	j.resume, j.repeated = false, false
	_ = j.root.Remove(j.marker + ".new")
	info, err := j.root.Lstat(j.marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256 {
		return
	}
	f, err := j.root.Open(j.marker)
	if err != nil {
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 257))
	var prev bootRecord
	if err == nil && len(data) <= 256 && json.Unmarshal(data, &prev) == nil && prev.valid() {
		j.resume = prev.Stage != bootRunning || prev.Reason != ""
		j.repeated = j.resume && prev.Reason != ""
	}
}

// Before the backend is resolved the installation marker can only gate
// startup. Once identified, consume only this opaque profile's marker.
// A different account's interrupted boot never authorizes recovery here.
func (j *bootJournal) bindSubject(profile string) bool {
	if len(profile) != 64 || j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.root == nil {
		return false
	}
	if _, err := hex.DecodeString(profile); err != nil {
		return false
	}
	j.marker = "boot-stage-" + profile + ".json"
	j.readPrevious()
	r := bootRecord{Stage: bootServer}
	if j.resume {
		r.Reason = "resume_after_crash"
	}
	if j.write(r) {
		_ = j.root.Remove(bootMarker)
	}
	j.reportResume()
	return j.resume
}

func (j *bootJournal) stage(stage bootStage) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	r := bootRecord{Stage: stage}
	if stage == bootRunning {
		j.resume, j.repeated = false, false
	} else if j.resume {
		r.Reason = "resume_after_crash"
	}
	j.write(r)
}

func (j *bootJournal) fail(reason string) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.write(bootRecord{Stage: j.last.Stage, Reason: reason})
}

func (j *bootJournal) write(r bootRecord) bool {
	if j.root == nil || !r.valid() {
		return false
	}
	j.last = r
	tmp := j.marker + ".new"
	f, err := j.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false
	}
	err = json.NewEncoder(f).Encode(r)
	if closeErr := f.Close(); err != nil || closeErr != nil || j.root.Rename(tmp, j.marker) != nil {
		_ = j.root.Remove(tmp)
		return false
	}
	return true
}

func (j *bootJournal) close(clean bool) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.root == nil {
		return
	}
	if clean {
		_ = j.root.Remove(j.marker)
		if j.marker != bootMarker {
			_ = j.root.Remove(bootMarker)
		}
	}
	j.root.Close()
	j.writer.Close()
	j.root = nil
}

func (j *bootJournal) reportResume() {
	if j.resume {
		diag.Warn("boot", "resume_after_crash")
	}
}
