package memory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/google/uuid"
)

var owner = Principal{who.ProfileID, "ui", "page"}

func migration(text string) Migration {
	path := "memories/notes.md"
	data := raw(Object{"manifest": Object{"schemaVersion": 2, "exportedAt": "2027-01-01T00:00:00.000Z", "entries": []Object{{"path": path, "bytes": len(text), "revision": 0, "sha256": sha([]byte(text))}}}, "files": []string{text}})
	return Migration{uuid.NewString(), sha(data), 0, 1, data}
}
func TestMigrationReplay(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s := New(root, testKeys{})
	m := migration("café\r\n报告")
	expect(t, s.Migrate(ctx, who, "chunk", m), "INVALID_ARGUMENT")
	buf := m.Data
	m.Count = 2
	m.Data = buf[:48]
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "CORRUPT")
	s = New(root, testKeys{})
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	m.Data = []byte("bad")
	expect(t, s.Migrate(ctx, owner, "chunk", m), "IDEMPOTENCY_MISMATCH")
	m.Index = 1
	m.Data = buf[48:]
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "")
	p := "memories/notes.md"
	expect(t, run(s, who, "append", Object{"path": p, "ifRevision": 1, "requestId": uuid.NewString(), "content": "later"}), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "")
	if got := run(s, who, "read", Object{"path": p})["content"]; got != "café\n报告\nlater" {
		t.Fatal(got)
	}
	expect(t, s.Migrate(ctx, owner, "publish", migration("old")), "CONFLICT")
	if err := os.Remove(filepath.Join(root, "memory", "v2", owner.ProfileID, "HEAD")); err != nil {
		t.Fatal(err)
	}
	expect(t, s.Migrate(ctx, owner, "publish", m), "LOCKED")
}
func TestMigrationInvalid(t *testing.T) {
	for _, pair := range [][2]string{{"schemaVersion\":2", "schemaVersion\":1"}, {"schemaVersion\":2", "schemaVersion\":3"}, {"files\":", "files\":[],\"files\":"}, {"bytes\":4", "bytes\":5"}, {"text", "edit"}, {"notes.md", "other.md"}} {
		m := migration("text")
		m.Data = []byte(strings.Replace(string(m.Data), pair[0], pair[1], 1))
		m.SHA256 = sha(m.Data)
		s := New(t.TempDir(), testKeys{})
		expect(t, s.Migrate(t.Context(), owner, "chunk", m), "")
		if s.Migrate(t.Context(), owner, "publish", m)["ok"] == true {
			t.Fatal(pair)
		}
		expect(t, s.Migrate(t.Context(), owner, "cancel", m), "")
		if s.Status(t.Context(), owner)["primary"] != false {
			t.Fatal(pair)
		}
	}
}
func TestMigrationAndRecoveryInterrupt200(t *testing.T) {
	ctx := t.Context()
	for _, cutover := range []bool{true, false} {
		root := t.TempDir()
		s := New(root, testKeys{})
		m := migration("first")
		expect(t, s.Migrate(ctx, owner, "chunk", m), "")
		if !cutover {
			expect(t, s.Migrate(ctx, owner, "publish", m), "")
		}
		for i := range 200 {
			current, cancel := context.WithCancel(ctx)
			s.fault = func(r *os.Root, id string) error {
				path := "commits/" + id + ".json"
				switch i % 4 {
				case 0:
					return syscall.ENOSPC
				case 1:
					return r.WriteFile(path, []byte("{"), 0600)
				case 2:
					cancel()
					return nil
				default:
					b, _ := r.ReadFile(path)
					b[20] ^= 1
					return r.WriteFile(path, b, 0600)
				}
			}
			if cutover {
				if s.Migrate(current, owner, "publish", m)["ok"] == true {
					t.Fatal(i)
				}
			} else {
				data, _ := s.Run(current, who, "memory_write", raw(args(i, 0, "candidate")))
				if !strings.Contains(string(data), `"ok":false`) {
					t.Fatal(i, string(data))
				}
			}
			cancel()
			s = New(root, testKeys{})
			if s.Status(ctx, owner)["primary"] != !cutover {
				t.Fatal(i)
			}
			if !cutover && run(s, who, "read", Object{"path": "memories/notes.md"})["content"] != "first" {
				t.Fatal(i)
			}
			other := owner
			other.ProfileID = "other_profile_012345"
			if s.Status(ctx, other)["primary"] != false {
				t.Fatal(i)
			}
		}
		expect(t, s.Migrate(ctx, owner, "publish", m), "")
	}
}
func TestClearOnlyCurrentUI(t *testing.T) {
	s := New(t.TempDir(), testKeys{})
	ctx := t.Context()
	m := migration("old")
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "")
	expect(t, s.ClearArchive(ctx, who, 1), "FORBIDDEN")
	expect(t, run(s, who, "write", args(1, 0, "keep")), "")
	expect(t, s.ClearArchive(ctx, owner, 1), "CONFLICT")
	expect(t, s.ClearArchive(ctx, owner, 2), "")
	expect(t, run(s, who, "read", Object{"path": "memories/notes.md"}), "NOT_FOUND")
	expect(t, run(s, who, "read", Object{"path": path}), "")
}

type wrongKey struct{}

func (wrongKey) Key(context.Context, string) ([]byte, error) {
	return []byte(strings.Repeat("x", 32)), nil
}
func TestCutoverWrongKey(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	s := New(root, testKeys{})
	m := migration("private")
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "")
	bad := New(root, wrongKey{})
	expect(t, bad.Status(ctx, owner), "LOCKED")
	expect(t, bad.Migrate(ctx, owner, "publish", migration("")), "LOCKED")
	expect(t, run(bad, who, "write", args(3, 0, "x")), "LOCKED")
	if got := run(s, who, "read", Object{"path": "memories/notes.md"}); got["content"] != "private" {
		t.Fatal(got)
	}
}

func TestMigrationRejectsNullFile(t *testing.T) {
	s := New(t.TempDir(), testKeys{})
	m := migration("")
	m.Data = []byte(strings.Replace(string(m.Data), `"files":[""]`, `"files":[null]`, 1))
	m.SHA256 = sha(m.Data)
	expect(t, s.Migrate(t.Context(), owner, "chunk", m), "")
	expect(t, s.Migrate(t.Context(), owner, "publish", m), "CORRUPT")
}
