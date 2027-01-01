package memory

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type rotatingKeys struct{ current, next []byte }

func (k *rotatingKeys) Key(context.Context, string) ([]byte, error) { return k.current, nil }
func (k *rotatingKeys) NextKey(string) ([]byte, error)              { return k.next, nil }
func (k *rotatingKeys) StageKey(_ string, key []byte) error         { k.next = bytes.Clone(key); return nil }
func (k *rotatingKeys) FinishKey(_ string, promote []byte) error {
	if promote != nil {
		k.current = bytes.Clone(promote)
	}
	k.next = nil
	return nil
}

func TestRotationCandidateAndCollection(t *testing.T) {
	ctx := t.Context()
	keys := &rotatingKeys{current: make([]byte, 32)}
	root := t.TempDir()
	dir := filepath.Join(root, "memory", "v2", owner.ProfileID)
	s := New(root, keys)
	m := migration("secret")
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "")
	const notes = "memories/notes.md"
	old := inspectHead(t, s).Files[notes]
	oldHead, _ := os.ReadFile(filepath.Join(dir, "HEAD"))
	expect(t, s.RotateKey(ctx, who), "FORBIDDEN")
	s.fault = func(r *os.Root, id string) error {
		expect(t, New(root, keys).Maintain(ctx, owner), "BUSY")
		vault, err := newVault(keys.next)
		if err != nil {
			return err
		}
		candidate := snapshot{root: r, vault: vault}
		if err = candidate.loadCommit(owner.ProfileID, id); err != nil {
			return err
		}
		// Damage an object after its own immediate read-back.
		return r.WriteFile("objects/"+candidate.Files[notes].ID+".bin", []byte("broken"), 0600)
	}
	expect(t, s.RotateKey(ctx, owner), "CORRUPT")
	if got, e := os.ReadFile(filepath.Join(dir, "HEAD")); e != nil || !bytes.Equal(got, oldHead) || keys.next == nil {
		t.Fatal("published incomplete candidate")
	}
	s = New(root, keys)
	if got := run(s, who, "read", Object{"path": notes}); got["content"] != "secret" || keys.next != nil {
		t.Fatal("failed to recover original")
	}
	expect(t, s.RotateKey(ctx, owner), "")
	live := inspectHead(t, s).Files[notes]
	if old.ID == live.ID || live.Revision != old.Revision || live.Modified != old.Modified {
		t.Fatal("wrong object identity or metadata")
	}
	oldVault, _ := newVault(make([]byte, 32))
	ciphertext, err := os.ReadFile(filepath.Join(dir, "objects", live.ID+".bin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = oldVault.Open(ciphertext, aad(owner.ProfileID, "object", live.ID, live.Revision)); err == nil {
		t.Fatal("old key opened rotated object")
	}
	if res := s.Maintain(ctx, owner); res["objectsDeferred"] != true {
		t.Fatal(res)
	}
	setAge(t, dir, time.Now().Add(-31*day))
	expect(t, s.Maintain(ctx, owner), "")
	requireFile(t, filepath.Join(dir, "objects", old.ID+".bin"), false)
	requireFile(t, filepath.Join(dir, "commits", string(oldHead)+".json"), false)
	requireFile(t, filepath.Join(dir, "objects", live.ID+".bin"), true)
	if run(New(root, keys), who, "read", Object{"path": notes})["content"] != "secret" {
		t.Fatal("rotated object lost")
	}
}
