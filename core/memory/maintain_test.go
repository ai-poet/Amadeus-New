package memory

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
)

func inspectHead(t *testing.T, s *Store) *commit {
	t.Helper()
	var c *commit
	expect(t, s.transaction(t.Context(), owner, func(v *snapshot) (Object, error) {
		c = v.commit
		return Object{"ok": true}, nil
	}), "")
	return c
}
func requireFile(t *testing.T, name string, present bool) {
	t.Helper()
	_, err := os.Stat(name)
	if present && err != nil || !present && !os.IsNotExist(err) {
		t.Fatalf("unexpected file presence %s: %v", filepath.Base(name), err)
	}
}
func setAge(t *testing.T, root string, at time.Time) {
	t.Helper()
	for _, dir := range []string{"commits", "objects", "migration", "staging"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if err = os.Chtimes(filepath.Join(root, dir, e.Name()), at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
}
func TestMaintainRetention(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	now := start
	root := t.TempDir()
	dir := filepath.Join(root, "memory", "v2", owner.ProfileID)
	open := func() *Store { s := New(root, testKeys{}); s.now = func() time.Time { return now }; return s }
	s := open()
	m := migration("persistent")
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "")
	expect(t, run(s, who, "write", args(1, 0, "discard")), "")
	del := args(2, 2, "")
	if err := s.Approve(who, "memory_delete", raw(del)); err != nil {
		t.Fatal(err)
	}
	id := run(s, who, "delete", del)["deleteId"].(string)
	const notes = "memories/notes.md"
	expect(t, s.transaction(ctx, owner, func(v *snapshot) (Object, error) {
		v.Receipts["pending"] = receipt{State: "executing", Until: start.UnixMilli()}
		v.Trash["shared"] = tombstone{path, v.Files[notes], start.Add(30 * day).UnixMilli()}
		return Object{"ok": true}, v.save(ctx)
	}), "")
	before := inspectHead(t, s)
	trash := filepath.Join(dir, "objects", before.Trash[id].Doc.ID+".bin")
	live := filepath.Join(dir, "objects", before.Files[notes].ID+".bin")
	stale := []string{filepath.Join(dir, "staging", uuid.NewString()), filepath.Join(dir, "migration", uuid.NewString()+"-0"), filepath.Join(dir, "objects", uuid.NewString()+".bin")}
	for _, n := range stale {
		if err := os.WriteFile(n, []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	setAge(t, dir, start)
	expect(t, s.Maintain(ctx, who), "FORBIDDEN")
	now = start.Add(7*day - time.Millisecond)
	expect(t, s.Maintain(ctx, owner), "")
	if len(inspectHead(t, s).Receipts) != 3 {
		t.Fatal("early expiry")
	}
	now = start.Add(7 * day)
	expect(t, s.Maintain(ctx, owner), "")
	if len(inspectHead(t, s).Receipts) != 1 {
		t.Fatal("receipt sweep")
	}
	head := func() string {
		b, e := os.ReadFile(filepath.Join(dir, "HEAD"))
		if e != nil {
			t.Fatal(e)
		}
		return filepath.Join(dir, "commits", string(b)+".json")
	}
	old := head()
	// Pin the mtime independently of the fake clock, including compaction.
	setAge(t, dir, start)
	now = start.Add(30*day - time.Millisecond)
	expect(t, s.Maintain(ctx, owner), "")
	for _, n := range append(stale, trash, live, old) {
		requireFile(t, n, true)
	}
	now = start.Add(30 * day)
	s.fault = func(*os.Root, string) error { return syscall.ENOSPC }
	expect(t, s.Maintain(ctx, owner), "QUOTA_EXCEEDED")
	if head() != old {
		t.Fatal("HEAD changed")
	}
	for _, n := range append(stale, trash, live, old) {
		requireFile(t, n, true)
	}
	expect(t, New(root, wrongKey{}).Maintain(ctx, owner), "LOCKED")
	s = open()
	expect(t, s.Maintain(ctx, owner), "")
	for _, n := range append(stale, trash, old) {
		requireFile(t, n, false)
	}
	requireFile(t, live, true)
	requireFile(t, head(), true)
	expect(t, s.Restore(ctx, owner, id), "NOT_FOUND")
	setAge(t, dir, now)
	now = start.Add(90*day - time.Millisecond)
	expect(t, s.Maintain(ctx, owner), "")
	old = head()
	if len(inspectHead(t, s).Audit) != 3 {
		t.Fatal("early audit expiry")
	}
	now = start.Add(90 * day)
	expect(t, s.Maintain(ctx, owner), "")
	requireFile(t, old, false)
	s = open()
	c := inspectHead(t, s)
	if len(c.Audit)+len(c.Trash) != 0 || len(c.Receipts) != 1 || c.Receipts["pending"].State != "executing" {
		t.Fatal("expired or pending records")
	}
	if run(s, who, "read", Object{"path": notes})["content"] != "persistent" || len(run(s, who, "search", Object{"query": "persistent"})["items"].([]any)) != 1 {
		t.Fatal("lost current")
	}
	expect(t, run(s, who, "write", args(3, 0, "after")), "")
}
func TestMaintainProtectsRetainedAndCorrupt(t *testing.T) {
	s := New(t.TempDir(), testKeys{})
	dir := filepath.Join(s.root, "memory", "v2", owner.ProfileID)
	expect(t, run(s, who, "write", args(1, 0, "old")), "")
	old := filepath.Join(dir, "objects", inspectHead(t, s).Files[path].ID+".bin")
	setAge(t, dir, time.Now().Add(-31*day))
	expect(t, run(s, who, "append", args(2, 1, "recent")), "")
	// The recent reservation still points to the old object.
	expect(t, s.Maintain(t.Context(), owner), "")
	requireFile(t, old, true)
	setAge(t, dir, time.Now().Add(-31*day))
	live := filepath.Join(dir, "objects", inspectHead(t, s).Files[path].ID+".bin")
	if err := os.WriteFile(live, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	expect(t, s.Maintain(t.Context(), owner), "CORRUPT")
	requireFile(t, old, true)
}
