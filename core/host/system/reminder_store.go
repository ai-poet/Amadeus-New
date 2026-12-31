package system

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ResolvedPath expands a leading ~/ in the persistence file path.
func (s *ReminderService) ResolvedPath() (string, error) {
	return expandHomePath(s.path)
}

func expandHomePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		p = "~/.amadeus/reminders.json"
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

// ErrCorruptFile is returned by Load when the reminders file exists but cannot
// be parsed. The service then refuses to overwrite the file until it is repaired
// or the file is replaced.
var ErrCorruptFile = errors.New("reminders file is corrupt")

// errLoadSuperseded is returned by Load when the file could not be read
// consistently within its bounded retries: a write committed or the file was
// rewritten while it was being read. A running service keeps its in-memory
// state; a service that never loaded anything becomes read-only (no write may
// start from a list that does not reflect the file) until a later Load
// succeeds.
var errLoadSuperseded = errors.New("reminders: reload superseded by concurrent writes")

// ErrStorageUnready is returned by reminder writes while the store has no
// trustworthy view of its file: the first Load could not complete (a
// concurrent write kept changing the file while it was being read). The file
// is intact — it is left untouched until a later Load succeeds. Unlike
// ErrCorruptFile it does NOT ask the user to repair anything.
var ErrStorageUnready = errors.New("reminders: cannot load reminder data reliably, please reload or restart the app")

// Load reads reminders from disk. A missing file initializes an empty list
// (any previous list and its timers are replaced). Invalid JSON or an
// unreadable existing file returns an error (wrapping ErrCorruptFile) and keeps
// the service read-only (refusing later writes) until a later Load succeeds;
// the previously loaded list stays in memory. A successful Load clears the
// read-only state and stops every timer of the previous list.
//
// Ownership (review-r6 B1): the file is read WITHOUT holding s.mu (Notify /
// OnChange callbacks must never be taken, and a slow disk must not block
// reads). The read is a speculative snapshot: before committing it, Load
// verifies that nothing changed while it was reading — the file identity
// (inode/size/mtime) and the in-memory persist generation. A concurrent
// Create/Update/Delete, a timer fire or a delivery result bumps the persist
// generation; a manual file rewrite changes the file identity. On either the
// read is discarded and retried, so a stale read can never overwrite a write
// that committed meanwhile. After a bounded number of attempts Load returns
// an error and leaves the current state untouched.
//
// Hot reload contract (review-r5 S2): on a started service a successful Load
// reconciles the new list exactly like Start does (see reconcileLocked) —
// future items get timers, overdue daily/weekly items advance to their next
// occurrence (never left stranded in the past), and missed one-time items are
// caught up or skipped per MissedPolicy, except that a missed occurrence
// already being delivered/retried for the SAME schedule keeps its pending
// identity, attempt budget and deadline (see commitLoadLocked). The catch-up
// deliveries run outside the lock before Load returns; the OnChange signal is
// emitted first. Callers that load at startup must still call Start
// afterwards.
func (s *ReminderService) Load() error {
	path, err := s.ResolvedPath()
	if err != nil {
		return err
	}
	const maxLoadAttempts = 3
	for attempt := 0; attempt < maxLoadAttempts; attempt++ {
		s.mu.Lock()
		genBefore := s.persistGen
		hook := s.afterLoadCapture
		s.mu.Unlock()
		if hook != nil {
			hook()
		}

		// Snapshot the file identity BEFORE reading: a replacement racing
		// with ReadFile is detected by comparing with a fresh stat after it.
		stBefore, statErr := os.Stat(path)
		raw, readErr := os.ReadFile(path)
		if readErr == nil || os.IsNotExist(readErr) {
			if statErr == nil && stBefore != nil && !identicalFile(stBefore, path) {
				// The file was replaced/re-written while it was read: retry
				// with a fresh identity / content.
				continue
			}
			if readErr == nil && (statErr != nil || stBefore == nil) {
				continue
			}
		}
		s.mu.Lock()
		afterRead := s.afterLoadRead
		s.mu.Unlock()
		if afterRead != nil {
			afterRead()
		}
		s.mu.Lock()
		if s.persistGen != genBefore {
			// A write (CRUD, timer fire, delivery result) committed while the
			// file was being read: the bytes may predate it. Retry.
			s.mu.Unlock()
			continue
		}
		if readErr != nil && !os.IsNotExist(readErr) {
			// The file exists (or cannot be inspected): never overwrite what
			// could not be read.
			s.readOnlyErr = fmt.Errorf("%w: read reminders file: %v", ErrCorruptFile, readErr)
			s.mu.Unlock()
			return s.readOnlyErr
		}
		loaded := make(map[string]Reminder)
		if readErr == nil {
			var list []Reminder
			if parseErr := json.Unmarshal(raw, &list); parseErr != nil {
				s.readOnlyErr = fmt.Errorf("%w: parse reminders file: %v", ErrCorruptFile, parseErr)
				s.mu.Unlock()
				return s.readOnlyErr
			}
			for _, r := range list {
				if strings.TrimSpace(r.ID) == "" {
					continue
				}
				loaded[r.ID] = withNextAt(r)
			}
		}
		return s.commitLoadLocked(loaded)
	}
	// Every speculative read conflicted with a concurrent write or a file
	// rewrite. A running service keeps its (healthy) in-memory snapshot and
	// simply retries later. A service that never loaded anything has NO
	// trustworthy view of the file: make it read-only so a Create cannot write
	// an empty list over reminders that were never read (review-r7 B1).
	s.mu.Lock()
	if !s.loadedOnce {
		s.readOnlyErr = ErrStorageUnready
	}
	s.mu.Unlock()
	return fmt.Errorf("%w (%s)", errLoadSuperseded, path)
}

// identicalFile reports whether path still refers to the same file version as
// before (same inode, size and modification time). A replaced/rewritten file
// fails the check.
func identicalFile(before os.FileInfo, path string) bool {
	after, err := os.Stat(path)
	if err != nil {
		return false
	}
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

// commitLoadLocked installs a loaded list (caller holds s.mu and has verified
// that no write committed since the read started) and, on a started service,
// reconciles it like Start. It releases s.mu before running the OnChange and
// the catch-up deliveries.
func (s *ReminderService) commitLoadLocked(loaded map[string]Reminder) error {
	// Invalidate every timer of the previous list: its generation must no longer
	// fire for an item that now has a different (or no) schedule.
	for id := range s.timers {
		s.stopTimerLocked(id)
	}
	// A missed one-time occurrence that is still being delivered or retried
	// (pendingMissed) and whose schedule is unchanged in the reloaded file
	// keeps its pending entry: inFlight, deadline, attempts and nextRetryAt
	// survive the reload, and the same occurrence is not sent a second time.
	// Anything else drops its pending entry.
	kept := make(map[string]*missedReminder)
	for id, pm := range s.pendingMissed {
		r, ok := loaded[id]
		if !ok || !r.Enabled || r.Repeat != "once" {
			continue
		}
		at, perr := time.Parse(time.RFC3339, r.At)
		if perr != nil || !at.Equal(pm.at) {
			continue
		}
		kept[id] = pm
	}
	s.nextGen++
	s.items = loaded
	s.pendingMissed = kept
	s.stopRetryLocked()
	s.readOnlyErr = nil
	s.loadedOnce = true
	// Hot reload: a started service reconciles the freshly loaded list exactly
	// like Start (timers for future items, overdue daily/weekly advanced to
	// their next occurrence, missed one-time items per MissedPolicy; the
	// kept pending entries are not reconciled again). The catch-up deliveries
	// run after s.mu is released, before commitLoadLocked returns.
	var toNotify []deliveryJob
	changed := false
	if s.started && !s.closed {
		toNotify, changed = s.reconcileLocked(kept)
		if changed {
			if perr := s.persistLocked(); perr != nil {
				s.logf("reminders: persist on reload: %v", perr)
			}
		}
		s.armRetryLocked()
	}
	live := !s.closed
	onChange := s.onChange
	s.mu.Unlock()
	if changed && live && onChange != nil {
		onChange()
	}
	for _, job := range toNotify {
		s.deliverJob(job)
	}
	return nil
}

// persistLocked writes the current list atomically (temp file + rename).
// Caller holds s.mu. On success it advances s.persistGen (the Load ownership
// token: see Load).
func (s *ReminderService) persistLocked() error {
	if s.readOnlyErr != nil {
		// The refusal keeps its cause: a corrupt file (repair it) vs. a
		// store whose data was not loaded reliably (reload / restart).
		return s.readOnlyErr
	}
	path, err := s.ResolvedPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	list := make([]Reminder, 0, len(s.items))
	for _, r := range s.items {
		list = append(list, withNextAt(r))
	}
	sortReminders(list)
	encoded, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dir, ".reminders-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	// Advance the ownership token: a Load that started reading before this
	// write must not commit its (stale) snapshot over it.
	s.persistGen++
	return nil
}
