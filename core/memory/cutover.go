package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Migration is deliberately limited to the two unowned Markdown files.
// Session replay is verified at the origin and never sent across the bridge.
type Migration struct {
	ID     string `json:"migrationId"`
	SHA256 string `json:"sha256"`
	Index  int    `json:"index"`
	Count  int    `json:"count"`
	Data   []byte `json:"data,omitempty"`
}
type entry struct {
	Path     string  `json:"path"`
	Bytes    *int    `json:"bytes"`
	SHA256   string  `json:"sha256"`
	Revision *uint64 `json:"revision"`
}
type bundle struct {
	Manifest struct {
		Schema     int       `json:"schemaVersion"`
		ExportedAt time.Time `json:"exportedAt"`
		Entries    []entry   `json:"entries"`
	} `json:"manifest"`
	Files []*string `json:"files"`
}

func sha(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func (s *Store) Status(ctx context.Context, p Principal) Object {
	return s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		if v.id != "" && v.MigrationID == "" {
			return nil, Code("LOCKED")
		}
		if err := v.verifyObjects(); err != nil {
			return nil, err
		}
		// Publication is final. Parts left after HEAD was switched cannot
		// resume or replace it, even if the process died before clearParts.
		pending := false
		if v.id == "" {
			entries, err := fs.ReadDir(v.root.FS(), "migration")
			if err != nil {
				return nil, err
			}
			pending = len(entries) > 0
		}
		return Object{"ok": true, "primary": v.id != "", "revision": v.Revision, "pendingMigration": pending}, nil
	})
}

// Migrate stages independently authenticated chunks. The migration ID is
// immutable for a source digest. Replaying a published ID never replaces edits.
func (s *Store) Migrate(ctx context.Context, p Principal, op string, m Migration) Object {
	if p.Actor != "ui" || !validID(m.ID) || len(m.SHA256) != 64 || m.Count < 1 || m.Count > 4 || m.Index < 0 || m.Index >= m.Count {
		return Error("INVALID_ARGUMENT")
	}
	return s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		binding := digest(m.ID, m.SHA256, m.Count)
		if v.id != "" {
			if v.MigrationID != binding {
				return nil, Code("CONFLICT")
			}
			return Object{"ok": true, "primary": true, "revision": v.Revision}, nil
		}
		file := func(i int) string { return fmt.Sprintf("%s-%d", m.ID, i) }
		ad := func(i int) []byte { return aad(p.ProfileID, "migration", binding, uint64(i)) }
		clearParts := func() {
			for i := range m.Count {
				_ = v.root.Remove("migration/" + file(i))
			}
		}
		part := func(i int) ([]byte, error) {
			b, err := read(v.root, "migration/"+file(i), 44000)
			if err != nil {
				return nil, err
			}
			return v.vault.Open(b, ad(i))
		}
		switch op {
		case "cancel":
			clearParts()
			return Object{"ok": true}, nil
		case "chunk":
			if len(m.Data) == 0 || len(m.Data) > 42<<10 {
				return nil, Code("TOO_LARGE")
			}
			dest := "migration/" + file(m.Index)
			if _, err := v.root.Lstat(dest); errors.Is(err, os.ErrNotExist) {
				// Never expose a partial encrypted part under its resumable ID.
				// The per-profile writer lock also serializes competing retries.
				tmp := uuid.NewString()
				defer v.root.Remove("staging/" + tmp)
				if err := immutable(v.root, "staging", tmp, v.vault.Seal(m.Data, ad(m.Index))); err != nil {
					return nil, err
				}
				raw, err := read(v.root, "staging/"+tmp, 44000)
				if err != nil {
					return nil, err
				}
				plain, err := v.vault.Open(raw, ad(m.Index))
				if err != nil || string(plain) != string(m.Data) {
					return nil, Code("CORRUPT")
				}
				if err := checkAccess(ctx); err != nil {
					return nil, err
				}
				if err := v.root.Rename("staging/"+tmp, dest); err != nil {
					return nil, err
				}
				if err := syncDir(v.root, "migration"); err != nil {
					return nil, err
				}
			} else if err != nil {
				return nil, err
			}
			got, e := part(m.Index)
			if e != nil || string(got) != string(m.Data) {
				return nil, Code("IDEMPOTENCY_MISMATCH")
			}
			return Object{"ok": true, "index": m.Index}, nil
		case "publish":
		default:
			return nil, Code("INVALID_ARGUMENT")
		}
		var raw []byte
		for i := range m.Count {
			b, e := part(i)
			if e != nil {
				return nil, Code("CORRUPT")
			}
			raw = append(raw, b...)
		}
		var b bundle
		if sha(raw) != m.SHA256 || json.Unmarshal(raw, &b, json.RejectUnknownMembers(true)) != nil ||
			b.Manifest.Schema != 2 || b.Manifest.ExportedAt.IsZero() || b.Manifest.Entries == nil || b.Files == nil ||
			len(b.Files) != len(b.Manifest.Entries) || len(b.Files) > 2 {
			return nil, Code("CORRUPT")
		}
		v.Revision = 1
		v.MigrationID = binding
		now := s.now()
		var paths []string
		for i, item := range b.Manifest.Entries {
			path := item.Path
			if path != "memories/user.md" && path != "memories/notes.md" {
				return nil, Code("PATH_DENIED")
			}
			if _, dup := v.Files[path]; dup {
				return nil, Code("DUPLICATE")
			}
			if b.Files[i] == nil {
				return nil, Code("CORRUPT")
			}
			data := *b.Files[i]
			if item.Bytes == nil || *item.Bytes != len(data) || item.Revision == nil || *item.Revision != 0 || sha([]byte(data)) != item.SHA256 || strings.HasPrefix(data, "\ufeff") {
				return nil, Code("CORRUPT")
			}
			text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(data)
			if code := checkBody(path, text); code != "" {
				return nil, code
			}
			if _, err := v.put(path, text, now.UnixMilli()); err != nil {
				return nil, err
			}
			// Exercise the actual search implementation against the unpublished snapshot.
			if sample := strings.TrimSpace(text); sample != "" {
				_, n := utf8.DecodeRuneInString(sample)
				hits, err := s.page(ctx, p, v, "memory_search", Object{"path": path, "query": sample[:n]})
				if err != nil || len(hits["items"].([]Object)) == 0 {
					return nil, Code("CORRUPT")
				}
			}
			paths = append(paths, path)
		}
		v.record(p, "migration", paths, now, true)
		if err := v.save(ctx); err != nil {
			return nil, err
		}
		clearParts()
		s.notify(p.ProfileID, v.Revision, paths)
		return Object{"ok": true, "primary": true, "revision": v.Revision}, nil
	})
}

// ClearArchive is an atomic UI-only action. It targets exactly the two
// documents shown in the confirmation, never topics, history or persona.
func (s *Store) ClearArchive(ctx context.Context, p Principal, rev uint64) Object {
	return s.ClearArchiveAction(ctx, p, rev, "")
}

func (s *Store) ClearArchiveAction(ctx context.Context, p Principal, rev uint64, id string) Object {
	if p.Actor != "ui" || rev == 0 {
		return Error("FORBIDDEN")
	}
	// Older local clients confirmed a specific archive revision without an ID.
	if id == "" {
		id = digest("legacy-clear", rev)
	}
	if !profileRE.MatchString(id) {
		return Error("INVALID_ARGUMENT")
	}
	return s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		action, replay := s.lookupAction(v, p, "memory.clear", id, Object{"revision": rev})
		if replay != nil {
			if replay["code"] == "IDEMPOTENCY_MISMATCH" {
				return Error("CONFLICT"), nil
			}
			return replay, nil
		}
		if v.MigrationID == "" || v.Revision != rev {
			return nil, Code("CONFLICT")
		}
		if err := action.begin(ctx, v); err != nil {
			return nil, err
		}
		paths := []string{"memories/user.md", "memories/notes.md"}
		for _, path := range paths {
			delete(v.Files, path)
		}
		v.Revision++
		v.record(p, "clear", paths, s.now(), true)
		out := Object{"ok": true, "revision": v.Revision}
		if err := action.finish(ctx, v, s.now(), out); err != nil {
			return nil, err
		}
		s.notify(p.ProfileID, v.Revision, paths)
		return out, nil
	})
}
