package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/contracts"
)

type testKeys struct{}

func (testKeys) Key(context.Context, string) ([]byte, error) { return make([]byte, 32), nil }

var who = Principal{"profile_0123456789", "model", "session"}

const path = "memories/topics/a.md"

func args(i, rev int, content string) Object {
	a := Object{"path": path, "ifRevision": rev, "requestId": fmt.Sprintf("req_%016d", i)}
	if content != "" {
		a["content"] = content
	}
	return a
}
func raw(v any) []byte { b, _ := json.Marshal(v); return b }
func run(s *Store, p Principal, op string, a Object) Object {
	b, e := s.Run(context.Background(), p, "memory_"+op, raw(a))
	if e != nil {
		panic(e)
	}
	var out Object
	if e = json.Unmarshal(b, &out); e != nil {
		panic(e)
	}
	return out
}
func expect(t *testing.T, r Object, code string) {
	t.Helper()
	if code == "" && r["ok"] != true || code != "" && r["code"] != code {
		t.Fatalf("expected %q, got %v", code, r)
	}
}
func normalize(v any) {
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			normalize(item)
		}
	case Object:
		for k, value := range x {
			switch k {
			case "modifiedAtMs", "restoreUntilMs":
				x[k] = float64(1)
			case "deleteId":
				x[k] = "delete_123456789"
			default:
				normalize(value)
			}
		}
	}
}
func TestSharedCases(t *testing.T) {
	b, e := os.ReadFile("../../contracts/memory.v2.cases.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases map[string][]struct {
		Tool          string
		Input, Result Object
	}
	if e = json.Unmarshal(b, &cases); e != nil {
		t.Fatal(e)
	}
	s := New(t.TempDir(), testKeys{})
	for _, group := range []string{"valid", "invalidInput", "invalidResult"} {
		for _, c := range cases[group] {
			if contracts.ValidRecord(c.Tool, c.Input, c.Result) != (group == "valid") {
				t.Fatalf("schema %s %v", group, c)
			}
			if group == "invalidResult" {
				continue
			}
			if c.Result["ok"] == true && (c.Tool == "memory_rename" || c.Tool == "memory_delete") {
				if e = s.Approve(who, c.Tool, raw(c.Input)); e != nil {
					t.Fatal(e)
				}
			}
			result := run(s, who, strings.TrimPrefix(c.Tool, "memory_"), c.Input)
			normalize(result)
			if !reflect.DeepEqual(result, c.Result) {
				t.Fatalf("%s %v: got %v want %v", group, c.Tool, result, c.Result)
			}
		}
	}
}
func TestConcurrencyAndRecovery(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, testKeys{})
	initial := args(1, 0, "private")
	expect(t, run(s, who, "write", initial), "")
	ch := make(chan Object, 2)
	for _, i := range []int{2, 3} {
		go func() { ch <- run(s, who, "append", args(i, 1, "second")) }()
	}
	a, b := <-ch, <-ch
	if a["ok"] != true {
		a, b = b, a
	}
	expect(t, a, "")
	expect(t, b, "CONFLICT")
	retried := args(2, 1, "second")
	retried["requestId"] = a["requestId"]
	expect(t, run(s, who, "append", retried), "")
	retried["content"] = "third"
	expect(t, run(s, who, "append", retried), "IDEMPOTENCY_MISMATCH")
	root := filepath.Join(dir, "memory", "v2", who.ProfileID)
	for _, sub := range []string{"objects", "commits", "staging"} {
		files, e := os.ReadDir(filepath.Join(root, sub))
		if e != nil {
			t.Fatal(e)
		}
		for _, file := range files {
			data, e := os.ReadFile(filepath.Join(root, sub, file.Name()))
			if e != nil || strings.Contains(string(data), "private") {
				t.Fatal("plaintext or read failure")
			}
		}
		if e = os.WriteFile(filepath.Join(root, sub, "incomplete"), []byte("{"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	s = New(dir, testKeys{})
	got := run(s, who, "read", Object{"path": path})
	if got["content"] != "private\nsecond" || got["revision"] != float64(2) {
		t.Fatal(got)
	}
	expect(t, run(New(dir, nil), who, "write", initial), "LOCKED")
	other := who
	other.ProfileID = "another_profile_01"
	expect(t, run(s, other, "read", Object{"path": path}), "NOT_FOUND")
	f, e := os.OpenFile(filepath.Join(root, "locks", "writer"), os.O_RDWR, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = lock(f); e != nil {
		t.Fatal(e)
	}
	expect(t, run(s, who, "append", args(5, 2, "x")), "BUSY")
}

func TestDeleteAndRestore(t *testing.T) {
	s := New(t.TempDir(), testKeys{})
	now := time.Now()
	s.now = func() time.Time { return now }
	expect(t, run(s, who, "write", args(1, 0, "hello")), "")
	del := args(2, 1, "")
	if e := s.Approve(who, "memory_delete", raw(del)); e != nil {
		t.Fatal(e)
	}
	other := who
	other.SessionID = "another"
	expect(t, run(s, other, "delete", del), "NEED_CONFIRMATION")
	now = now.Add(time.Minute)
	expect(t, run(s, who, "delete", del), "NEED_CONFIRMATION")
	if e := s.Approve(who, "memory_delete", raw(del)); e != nil {
		t.Fatal(e)
	}
	deleted := run(s, who, "delete", del)
	expect(t, deleted, "")
	expect(t, run(s, who, "read", Object{"path": path}), "NOT_FOUND")
	restored := s.Restore(t.Context(), who, deleted["deleteId"].(string))
	if restored["revision"] != uint64(3) {
		t.Fatal(restored)
	}
	expect(t, run(s, who, "append", args(5, 1, "again")), "CONFLICT")
	expect(t, run(s, who, "delete", del), "")
	if doc := run(s, who, "read", Object{"path": path}); doc["content"] != "hello" {
		t.Fatal(doc)
	}
}

func TestPathsAndLimits(t *testing.T) {
	for _, p := range []string{"memories/topics/nul.md", "/memories/notes.md", "memories/topics/../x.md", "memories/topics/a%2fb.md", "memories/topics/a\\b.md", "memories/topics/" + strings.Repeat("a", 65) + ".md", "memories/topics/con.md", "memories/topics/a.md "} {
		if PathAllowed(p) {
			t.Fatal(p)
		}
	}
	for range 1000 {
		if PathAllowed("memories/topics/" + string(rune(rand.IntN(10000)+128)) + ".md") {
			t.Fatal("non ASCII path")
		}
	}
	dir := t.TempDir()
	if e := os.Symlink(t.TempDir(), filepath.Join(dir, "memory")); e != nil {
		t.Skip(e)
	}
	expect(t, run(New(dir, testKeys{}), who, "write", args(1, 0, "x")), "PATH_DENIED")
	s := New(t.TempDir(), testKeys{})
	for _, test := range []struct{ body, code string }{{" ", "INVALID_ARGUMENT"}, {strings.Repeat("字", 22000), "TOO_LARGE"}, {"x\nx", "DUPLICATE"}, {strings.Repeat("🙂", 1001), "TOO_LARGE"}} {
		a := args(1, 0, test.body)
		a["path"] = "memories/notes.md"
		expect(t, run(s, who, "write", a), test.code)
	}
}
func TestCursor(t *testing.T) {
	s := New(t.TempDir(), testKeys{})
	now := time.Now()
	s.now = func() time.Time { return now }
	for i, k := range []string{"memories/topics/b.md", path} {
		a := args(i, 0, strings.Repeat("x", 300)+"[.*]\n[.*]")
		a["path"] = k
		expect(t, run(s, who, "write", a), "")
	}
	for _, op := range []string{"list", "search"} {
		a := Object{"limit": 1}
		if op == "search" {
			a["query"] = "[.*]"
		}
		page := run(s, who, op, a)
		expect(t, page, "")
		item := page["items"].([]any)[0].(Object)
		if item["path"] != path || op == "search" && !strings.Contains(item["snippet"].(string), "[.*]") {
			t.Fatal(item)
		}
		a["cursor"] = page["cursor"]
		expect(t, run(s, who, op, a), "")
		a["limit"] = 2
		expect(t, run(s, who, op, a), "CURSOR_STALE")
		a["limit"] = 1
		now = now.Add(6 * time.Minute)
		expect(t, run(s, who, op, a), "CURSOR_STALE")
	}
}

func TestRevokedBeforeHEAD(t *testing.T) {
	s := New(t.TempDir(), testKeys{})
	expect(t, run(s, who, "write", args(1, 0, "original")), "")
	calls := 0
	ctx := WithAuthorization(t.Context(), func() bool { calls++; return calls < 3 })
	b, e := s.Run(ctx, who, "memory_append", raw(args(2, 1, "uncommitted")))
	if e != nil || !strings.Contains(string(b), "FORBIDDEN") {
		t.Fatal(string(b), e)
	}
	if got := run(s, who, "read", Object{"path": path}); got["content"] != "original" || got["revision"] != float64(1) {
		t.Fatal(got)
	}
	expect(t, run(s, who, "append", args(2, 1, "uncommitted")), "")
}
func TestUnicode(t *testing.T) {
	for _, q := range []string{`\uDC00`, `\uD800x`, `\uD800\uD800`} {
		if _, code := Parse("memory_search", rawQuery(q)); code != "INVALID_ARGUMENT" {
			t.Fatal(q)
		}
	}
	for _, q := range []string{`\uD83D\uDE00`, `\uFFFD`, `\\uD800`} {
		if _, code := Parse("memory_search", rawQuery(q)); code != "" {
			t.Fatal(q, code)
		}
	}
}
func rawQuery(q string) []byte { return []byte(`{"query":"` + q + `"}`) }

func TestInventory(t *testing.T) {
	files := map[string][]byte{"memories/notes.md": []byte("中😀"), "memories/user.md": []byte(strings.Repeat("a", 1201))}
	items, e := Inventory(files)
	if e != nil || items[0].Bytes != 7 || items[0].Review || !items[1].Review || len(items[0].SHA256) != 64 {
		t.Fatal(items, e)
	}
	files["memories/persona.md"] = []byte("private")
	if _, e = Inventory(files); e != Code("PATH_DENIED") {
		t.Fatal(e)
	}
}

func TestRetentionAndWatch(t *testing.T) {
	s := New(t.TempDir(), testKeys{})
	now := time.Now()
	s.now = func() time.Time { return now }
	watch, err := s.Watch(t.Context(), who, 0)
	if err != nil {
		t.Fatal(err)
	}
	create := args(1, 0, "draft")
	expect(t, run(s, who, "write", create), "")
	select {
	case change := <-watch:
		if change.Revision != 1 || change.Paths[0] != path {
			t.Fatal(change)
		}
	default:
		t.Fatal("missing committed change")
	}
	now = now.Add(7 * day)
	expect(t, run(s, who, "write", create), "ALREADY_EXISTS")
	del := args(2, 1, "")
	if err = s.Approve(who, "memory_delete", raw(del)); err != nil {
		t.Fatal(err)
	}
	d := run(s, who, "delete", del)
	expect(t, d, "")
	now = now.Add(30 * day)
	expect(t, s.Restore(t.Context(), who, d["deleteId"].(string)), "NOT_FOUND")
	if r := run(s, who, "write", create); r["revision"] != float64(3) {
		t.Fatal(r)
	}
}
