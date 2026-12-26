package appserver

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

const pickedFileTTL = 5 * time.Minute

// PickedEntry describes a host-picked file registered for short-lived loopback
// streaming to the WebView over GET /api/system/picked/<id>.
type PickedEntry struct {
	Name      string
	MIME      string
	Data      []byte // in-memory bytes (used for PickImages / TakePhoto)
	Path      string // on-disk path (streamed directly for large PickFiles audio)
	Temporary bool   // if true, Path is removed on expiry or Close
	Size      int64
}

type storedPick struct {
	PickedEntry
	expiresAt time.Time
}

// PickedStore holds short-lived file handles picked via native OS pickers.
type PickedStore struct {
	mu      sync.Mutex
	entries map[string]storedPick
	now     func() time.Time
}

func NewPickedStore() *PickedStore {
	return &PickedStore{
		entries: make(map[string]storedPick),
		now:     time.Now,
	}
}

func (s *PickedStore) Register(e PickedEntry) (host.PickedFileInfo, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return host.PickedFileInfo{}, err
	}
	id := hex.EncodeToString(raw[:])

	name := strings.TrimSpace(e.Name)
	if name == "" && e.Path != "" {
		name = filepath.Base(e.Path)
	}
	if name == "" {
		name = "file"
	}
	mimeType := strings.TrimSpace(e.MIME)
	if mimeType == "" {
		mimeType = contentTypeForExt(filepath.Ext(name))
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	size := e.Size
	if size <= 0 {
		if len(e.Data) > 0 {
			size = int64(len(e.Data))
		} else if e.Path != "" {
			if info, err := os.Stat(e.Path); err == nil {
				size = info.Size()
			}
		}
	}
	e.Name = name
	e.MIME = mimeType
	e.Size = size

	now := s.now()
	s.mu.Lock()
	s.pruneLocked(now)
	s.entries[id] = storedPick{
		PickedEntry: e,
		expiresAt:   now.Add(pickedFileTTL),
	}
	s.mu.Unlock()

	return host.PickedFileInfo{
		ID:   id,
		Name: name,
		MIME: mimeType,
		Size: size,
		URL:  "/api/system/picked/" + id,
	}, nil
}

func (s *PickedStore) lookup(id string) (storedPick, bool) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	entry, ok := s.entries[id]
	return entry, ok
}

func (s *PickedStore) pruneLocked(now time.Time) {
	for id, e := range s.entries {
		if now.After(e.expiresAt) {
			if e.Temporary && e.Path != "" {
				_ = os.Remove(e.Path)
			}
			delete(s.entries, id)
		}
	}
}

func (s *PickedStore) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, e := range s.entries {
		if e.Temporary && e.Path != "" {
			_ = os.Remove(e.Path)
		}
		delete(s.entries, id)
	}
}

func (h *Handler) handlePicked(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeSystemError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.systemToken != "" {
		got := r.Header.Get("X-Amadeus-Token")
		if len(got) != len(h.systemToken) || subtle.ConstantTimeCompare([]byte(got), []byte(h.systemToken)) != 1 {
			writeSystemError(w, http.StatusUnauthorized, "invalid or missing X-Amadeus-Token")
			return
		}
	}
	if h.picked == nil || id == "" || strings.Contains(id, "/") {
		writeSystemError(w, http.StatusNotFound, "picked file not found")
		return
	}
	entry, ok := h.picked.lookup(id)
	if !ok {
		writeSystemError(w, http.StatusNotFound, "picked file not found or expired")
		return
	}

	w.Header().Set("Content-Type", entry.MIME)
	w.Header().Set("Cache-Control", "no-store")

	if len(entry.Data) > 0 {
		http.ServeContent(w, r, entry.Name, time.Time{}, bytes.NewReader(entry.Data))
		return
	}
	if entry.Path != "" {
		f, err := os.Open(entry.Path)
		if err != nil {
			writeSystemError(w, http.StatusNotFound, "picked file unreadable")
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			writeSystemError(w, http.StatusInternalServerError, "stat picked file failed")
			return
		}
		http.ServeContent(w, r, entry.Name, info.ModTime(), f)
		return
	}
	writeSystemError(w, http.StatusNotFound, "picked file empty")
}
