package memory

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/contracts"
)

type receiptKeys struct {
	testKeys
	value byte
}

func (k receiptKeys) ReceiptKey() ([]byte, error) { return bytes.Repeat([]byte{k.value}, 32), nil }

func invokeAction(t *testing.T, s *Store, p Principal, name string, a Object, code string, changed bool) []byte {
	t.Helper()
	b, wrote, err := s.RunAction(t.Context(), p, name, raw(a))
	var out Object
	if err != nil || json.Unmarshal(b, &out) != nil || !contracts.ValidRecord(name, a, out) || wrote != changed {
		t.Fatalf("%s invalid result or write count: wrote=%v err=%v", name, wrote, err)
	}
	expect(t, out, code)
	return b
}

func TestMemoryActionReceiptsAndRecovery(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	open := func() *Store {
		s := New(dir, receiptKeys{value: 1})
		s.now = func() time.Time { return now }
		return s
	}
	p := who
	s := open()
	rename := args(4, 3, "")
	rename["to"] = "memories/topics/b.md"
	del := args(5, 4, "")
	del["path"] = rename["to"]
	actions := []struct {
		op       string
		input    Object
		approval bool
	}{
		{"memory_write", args(1, 0, "first"), false},
		{"memory_append", args(2, 1, "second"), false},
		{"memory_write", args(3, 2, "overwrite"), true},
		{"memory_rename", rename, true},
		{"memory_delete", del, true},
	}
	for i, test := range actions {
		if test.approval {
			invokeAction(t, s, p, test.op, test.input, "NEED_CONFIRMATION", false)
			if err := s.Approve(p, test.op, raw(test.input)); err != nil {
				t.Fatal(err)
			}
		}
		first := invokeAction(t, s, p, test.op, test.input, "", true)
		s = open()
		p.SessionID += "x"
		if err := s.Recover(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if replay := invokeAction(t, s, p, test.op, test.input, "", false); !bytes.Equal(first, replay) {
			t.Fatal("different receipt")
		}
		conflict := Object{}
		for k, v := range test.input {
			conflict[k] = v
		}
		conflict["path"] = "memories/topics/c.md"
		invokeAction(t, s, p, test.op, conflict, "CONFLICT", false)
		// Count real immutable object writes, audit entries and trash moves.
		files, err := os.ReadDir(filepath.Join(dir, "memory", "v2", p.ProfileID, "objects"))
		if err != nil || len(files) != min(i+1, 4) {
			t.Fatal(i, len(files), err)
		}
		check := s.transaction(t.Context(), p, func(v *snapshot) (Object, error) {
			if v.Revision != uint64(i+1) || len(v.Audit) != i+1 || len(v.Trash) != max(0, i-3) {
				t.Fatal("duplicate mutation")
			}
			return Object{"ok": true}, nil
		})
		expect(t, check, "")
	}
	first := actions[0]
	invokeAction(t, New(dir, wrongKey{}), p, first.op, first.input, "LOCKED", false)
	invokeAction(t, New(dir, receiptKeys{value: 2}), p, first.op, first.input, "LOCKED", false)
	other := p
	other.ProfileID = "other_profile_0001"
	invokeAction(t, s, other, first.op, first.input, "", true)
	other = p
	other.Actor = "ui"
	invokeAction(t, s, other, "memory_delete", del, "NOT_FOUND", false)
	now = now.Add(7*day - time.Millisecond)
	invokeAction(t, s, p, first.op, first.input, "", false)
	now = now.Add(time.Millisecond)
	invokeAction(t, s, p, first.op, first.input, "", true)
}

func TestMemoryActionInterruptedBeforeHEAD(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, testKeys{})
	input := args(1, 0, "not committed")
	saves := 0
	s.fault = func(*os.Root, string) error {
		saves++
		if saves == 2 {
			return syscall.ENOSPC
		}
		return nil
	}
	invokeAction(t, s, who, "memory_write", input, "RESULT_UNKNOWN", false)
	if saves != 2 {
		t.Fatal("fault missed")
	}
	s = New(dir, testKeys{})
	if err := s.Recover(t.Context(), who); err != nil {
		t.Fatal(err)
	}
	// Exercise the expiry sweep even with a finite legacy deadline.
	expect(t, s.transaction(t.Context(), who, func(v *snapshot) (Object, error) {
		key := digest(who.ProfileID, who.Actor, "memory_write", input["requestId"])
		pending := v.Receipts[key]
		if pending.State != "executing" {
			t.Fatal("missing reservation")
		}
		pending.Until = time.Now().Add(7 * day).UnixMilli()
		v.Receipts[key] = pending
		return Object{"ok": true}, v.save(t.Context())
	}), "")
	now := time.Now().Add(8 * day)
	s.now = func() time.Time { return now }
	other := args(2, 0, "separate")
	other["path"] = "memories/topics/other.md"
	invokeAction(t, s, who, "memory_write", other, "", true)
	invokeAction(t, s, who, "memory_write", input, "RESULT_UNKNOWN", false)
	invokeAction(t, s, who, "memory_write", args(1, 0, "different"), "CONFLICT", false)
	expect(t, run(s, who, "read", Object{"path": path}), "NOT_FOUND")
	files, err := os.ReadDir(filepath.Join(dir, "memory", "v2", who.ProfileID, "objects"))
	if err != nil || len(files) != 2 {
		t.Fatal("pending action executed again")
	}
}

func TestMemoryClearReceipt(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	s := New(dir, testKeys{})
	m := migration("private")
	expect(t, s.Migrate(ctx, owner, "chunk", m), "")
	expect(t, s.Migrate(ctx, owner, "publish", m), "")
	const id = "clear_1234567890"
	first := s.ClearArchiveAction(ctx, owner, 1, id)
	expect(t, first, "")
	s = New(dir, testKeys{})
	expect(t, s.ClearArchiveAction(ctx, who, 1, id), "FORBIDDEN")
	expect(t, s.ClearArchiveAction(ctx, owner, 2, id), "CONFLICT")
	if !bytes.Equal(raw(first), raw(s.ClearArchiveAction(ctx, owner, 1, id))) || s.Status(ctx, owner)["revision"] != uint64(2) {
		t.Fatal("clear replay")
	}
}
