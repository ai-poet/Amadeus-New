package diag

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxBytes     = 2 << 20
	maxAge       = 7 * 24 * time.Hour
	previewBytes = 32 << 10
	previewLines = 200
	fileName     = "events.jsonl"
)

// Store owns one local diagnostic file. There is no queue, retry or upload.
// A single lock serializes file access and revocation, including expiry.
type Store struct {
	mu      sync.Mutex
	dir     string
	now     func() time.Time
	limit   int
	enabled bool
	expires time.Time
	timer   *time.Timer
}

// NewStore prunes old data even on a restart without opt-in. It never creates
// a directory or a file until the first enabled event.
func NewStore(dataRoot string) *Store {
	return newStore(dataRoot, time.Now, maxBytes)
}

func newStore(root string, now func() time.Time, limit int) *Store {
	s := &Store{now: now, limit: max(0, min(limit, maxBytes))}
	if root != "" {
		s.dir = filepath.Join(root, "diagnostics")
		_, _ = s.Export()
	}
	return s
}

func (s *Store) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// SetEnabled(false) revokes collection and deletes previously collected data.
func (s *Store) SetEnabled(enabled bool) error {
	if !enabled {
		return s.Clear()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir == "" {
		return os.ErrInvalid
	}
	s.enabled = true
	return nil
}

// open refuses redirected diagnostics directories and non-regular event files.
func (s *Store) open(create bool) (*os.Root, int64, error) {
	if s.dir == "" {
		return nil, 0, os.ErrInvalid
	}
	if create {
		if err := os.MkdirAll(s.dir, 0700); err != nil {
			return nil, 0, err
		}
	}
	st, err := os.Lstat(s.dir)
	if err != nil {
		return nil, 0, err
	}
	if !st.IsDir() {
		return nil, 0, os.ErrInvalid
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, 0, err
	}
	info, err := root.Lstat(fileName)
	if create && errors.Is(err, os.ErrNotExist) {
		return root, 0, nil
	}
	if err == nil && !info.Mode().IsRegular() {
		err = os.ErrInvalid
	}
	if err != nil {
		root.Close()
		return nil, 0, err
	}
	return root, info.Size(), nil
}

func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled = false
	s.schedule(time.Time{})
	root, _, err := s.open(false)
	if err == nil {
		defer root.Close()
		err = root.Remove(fileName)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// schedule removes expired events even while the application is idle.
func (s *Store) schedule(expiry time.Time) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.expires = expiry
	if !expiry.IsZero() {
		s.timer = time.AfterFunc(expiry.Sub(s.now()), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.expires.Equal(expiry) {
				_, _ = s.readLocked()
			}
		})
	}
}

func (s *Store) append(r record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return
	}
	now := s.now()
	r.Timestamp = now.UnixMilli()
	line := r.clean().line()
	if len(line) > s.limit {
		return
	}
	root, size, err := s.open(true)
	if err != nil {
		return
	}
	defer root.Close()
	if size+int64(len(line)) > int64(s.limit) || (size > 0 && (s.expires.IsZero() || !now.Before(s.expires))) {
		_, _ = s.compact(root, size, now, line)
		return
	}
	f, err := root.OpenFile(fileName, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, err = f.Write(line)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		// Treat a short write as untrusted input on the next operation.
		s.schedule(time.Time{})
		return
	}
	if size == 0 {
		s.schedule(time.UnixMilli(r.Timestamp).Add(maxAge))
	}
}

// Preview returns at most the newest 200 complete lines and 32 KiB.
func (s *Store) Preview(limit int) ([]byte, error) {
	if limit <= 0 {
		return nil, nil
	}
	lines, err := s.Export()
	if err != nil {
		return nil, err
	}
	start := len(lines)
	for range min(limit, previewLines) {
		if start == 0 {
			break
		}
		i := bytes.LastIndexByte(lines[:start-1], '\n') + 1
		if len(lines)-i > previewBytes {
			break
		}
		start = i
	}
	return lines[start:], nil
}

// Export returns one sanitized JSON Lines snapshot, never a file path or
// the original bytes of an externally modified file.
func (s *Store) Export() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readLocked()
}

func (s *Store) readLocked() ([]byte, error) {
	root, size, err := s.open(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return s.compact(root, size, s.now(), nil)
}

// compact only reads the bounded tail. Decode into a closed schema, drop
// partial/torn lines and re-encode before returning or retaining anything.
func (s *Store) compact(root *os.Root, size int64, now time.Time, extra []byte) ([]byte, error) {
	f, err := root.Open(fileName)
	if err != nil {
		return nil, err
	}
	start := max(0, size-int64(s.limit)-1)
	raw, err := io.ReadAll(io.NewSectionReader(f, start, size-start))
	f.Close()
	if err != nil {
		return nil, err
	}
	tail := raw
	if start > 0 {
		_, tail, _ = bytes.Cut(tail, []byte{'\n'})
	}
	data := make([]byte, 0, len(raw)+len(extra))
	for {
		line, rest, ok := bytes.Cut(tail, []byte{'\n'})
		if !ok {
			break
		}
		tail = rest
		var r record
		if len(line) > 1024 || json.Unmarshal(line, &r) != nil || r.Timestamp <= now.Add(-maxAge).UnixMilli() || r.Timestamp > now.UnixMilli() {
			continue
		}
		data = append(data, r.clean().line()...)
	}
	data = append(data, extra...)
	for len(data) > s.limit {
		_, data, _ = bytes.Cut(data, []byte{'\n'})
	}
	if start > 0 || !bytes.Equal(raw, data) {
		// No second on-disk copy, including on a full disk or abrupt shutdown.
		if len(data) == 0 {
			err = root.Remove(fileName)
		} else {
			err = root.WriteFile(fileName, data, 0600)
		}
		if err != nil {
			return nil, err
		}
	}
	var expiry time.Time
	if len(data) > 0 {
		var first record
		_ = json.Unmarshal(data[:bytes.IndexByte(data, '\n')], &first)
		expiry = time.UnixMilli(first.Timestamp).Add(maxAge)
	}
	s.schedule(expiry)
	return data, nil
}
