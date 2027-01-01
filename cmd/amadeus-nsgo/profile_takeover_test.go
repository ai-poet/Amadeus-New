package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/core/mcp"
	"github.com/ai-poet/amadeus-system-new/core/memory"
)

const testConnection = "99999999-0000-4000-a000-000000000000"
const testNote = "local-private-rotation-value"
const createNote = `{"path":"memories/notes.md","requestId":"request_000000001","content":"` + testNote + `","ifRevision":0}`

func profileRequest(t *testing.T, h *ScopeHost, op string) memory.Object {
	t.Helper()
	s := h.profiles.current.Load()
	q := host.ProfileRequest{Action: op, Connection: testConnection, Value: "append"}
	if s != nil {
		q.Session = s.principal.SessionID
	}
	return h.ProfileData(t.Context(), q).(memory.Object)
}
func publishProfile(t *testing.T, h *ScopeHost) {
	t.Helper()
	data := []byte(`{"manifest":{"schemaVersion":2,"exportedAt":"2027-01-01T00:00:00.000Z","entries":[]},"files":[]}`)
	items, _ := memory.Inventory(map[string][]byte{"memories/notes.md": data})
	m := memory.Migration{ID: "00000000-0000-4000-a000-000000000000", Count: 1, Data: data, SHA256: items[0].SHA256}
	s := h.profiles.current.Load()
	call := func(op string) memory.Object {
		return h.ProfileData(t.Context(), host.ProfileRequest{Session: s.principal.SessionID, Action: op, Value: m.ID, Migration: m}).(memory.Object)
	}
	if s.primary.Load() || call("status")["takeover"] != "UNMIGRATED" || call("grant")["ok"] == true {
		t.Fatal("fresh profile")
	}
	if call("claim")["ok"] != true || call("publish")["ok"] == true || s.primary.Load() {
		t.Fatal("failed publication")
	}
	if call("chunk")["ok"] != true || call("status")["takeover"] != "MIGRATING" || s.primary.Load() {
		t.Fatal("pending")
	}
	if call("cancel")["ok"] != true || s.primary.Load() || call("status")["takeover"] != "UNMIGRATED" {
		t.Fatal("cancel")
	}
	for _, op := range []string{"claim", "chunk", "publish"} {
		if got := call(op); got["ok"] != true {
			t.Fatal(op, got)
		}
	}
	if !s.primary.Load() {
		t.Fatal("not activated on publication")
	}
}
func restartProfile(t *testing.T, root, profile string, secure config.SecretStore) *ScopeHost {
	t.Helper()
	h := newScopeHost(nil)
	r := &h.profiles
	r.broker = host.NewPermissionBroker("linux", nil, nil, nil)
	r.registry = mcp.NewRegistry()
	mcp.RegisterMemoryTools(r.registry, r, r)
	r.bind(t.Context(), root, profile, secure)
	return h
}
func profileTool(t *testing.T, h *ScopeHost, name, input string) memory.Object {
	t.Helper()
	r := &h.profiles
	res, err := r.registry.Call(r.bindMemory(testConnection)(t.Context()), "memory_"+name, json.RawMessage(input))
	var out memory.Object
	if err != nil || res.IsError || json.Unmarshal([]byte(mcp.ResultText(res)), &out) != nil || out["ok"] != true {
		t.Fatal(name, err, out["code"])
	}
	return out
}
func TestProfileTakeover(t *testing.T) {
	h, secure, root := testProfile(t)
	publishProfile(t, h)
	profile := h.profiles.current.Load().principal.ProfileID
	h = restartProfile(t, root, profile, secure)
	r := &h.profiles
	s := r.current.Load()
	if !s.primary.Load() || len(r.registry.List()) != 0 {
		t.Fatal("restart before grant")
	}
	if profileRequest(t, h, "grant")["ok"] != true || len(r.registry.List()) != 7 {
		t.Fatal("grant")
	}
	profileTool(t, h, "write", createNote)
	if profileTool(t, h, "read", `{"path":"memories/notes.md"}`)["content"] != testNote || len(profileTool(t, h, "search", `{"query":"rotation"}`)["items"].([]any)) != 1 {
		t.Fatal("read/search")
	}
	if profileRequest(t, h, "maintain")["ok"] != true {
		t.Fatal("maintenance")
	}
	old := r.MemoryPrincipal()
	for _, next := range []string{strings.Repeat("b", 64), profile, ""} {
		r.bind(t.Context(), root, next, secure)
		raw, err := r.Run(t.Context(), old, "memory_write", json.RawMessage(createNote))
		if err != nil || !bytes.Contains(raw, []byte("FORBIDDEN")) || s.grant.Load() != nil || s.ctx.Err() == nil || len(r.registry.List()) != 0 {
			t.Fatal("stale session")
		}
	}
}
func TestProfileLockout(t *testing.T) {
	for _, kind := range []string{"wrong", "missing", "receipt", "changedReceipt", "commit", "object"} {
		t.Run(kind, func(t *testing.T) {
			h, secure, root := testProfile(t)
			publishProfile(t, h)
			profileRequest(t, h, "grant")
			profileTool(t, h, "write", createNote)
			id := h.profiles.current.Load().principal.ProfileID
			dir := filepath.Join(root, "memory", "v2", id)
			head := filepath.Join(dir, "HEAD")
			before, err := os.ReadFile(head)
			if err != nil {
				t.Fatal(err)
			}
			want := "LOCKED"
			switch kind {
			case "wrong":
				err = secure.Set("memory.v2."+id, strings.Repeat("01", 32))
			case "missing":
				err = secure.Delete("memory.v2." + id)
			case "receipt":
				err = secure.Delete("receipt.v2." + id)
			case "changedReceipt":
				err = secure.Set("receipt.v2."+id, strings.Repeat("01", 32))
			case "commit", "object":
				want = "CORRUPT"
				file := filepath.Join(dir, "commits", string(before)+".json")
				if kind == "object" {
					objs, _ := os.ReadDir(filepath.Join(dir, "objects"))
					file = filepath.Join(dir, "objects", objs[0].Name())
				}
				err = os.WriteFile(file, []byte("{"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if profileRequest(t, h, "rotateKey")["ok"] == true || profileRequest(t, h, "maintain")["ok"] == true {
				t.Fatal("unsafe maintenance")
			}
			h = restartProfile(t, root, id, secure)
			if s := h.profiles.current.Load(); s != nil && s.primary.Load() {
				t.Fatal("unsafe takeover")
			}
			if res := profileRequest(t, h, "status"); res["takeover"] != want {
				t.Fatal(res["takeover"])
			}
			if profileRequest(t, h, "grant")["ok"] == true || len(h.profiles.registry.List()) != 0 {
				t.Fatal("granted")
			}
			if got, e := os.ReadFile(head); e != nil || !bytes.Equal(got, before) {
				t.Fatal("replaced HEAD")
			}
			for _, slot := range []string{"memory.v2.next", "memory.v2", "receipt.v2"} {
				_, ok, _ := secure.Get(slot + "." + id)
				if ok != (slot != "memory.v2.next" && !(slot == "memory.v2" && kind == "missing") && !(slot == "receipt.v2" && kind == "receipt")) {
					t.Fatal("unexpected key slot", slot)
				}
			}
		})
	}
}

type interruptedKeys struct {
	config.SecretStore
	stop string
}

func (k *interruptedKeys) Set(name, value string) error {
	if k.stop == "published" && strings.HasPrefix(name, "memory.v2.") && !strings.Contains(name, ".next.") {
		return errors.New("interrupted")
	}
	err := k.SecretStore.Set(name, value)
	if k.stop == "staged" && strings.Contains(name, ".next.") {
		return errors.New("interrupted")
	}
	return err
}
func (k *interruptedKeys) Delete(name string) error {
	if k.stop == "promoted" {
		return errors.New("interrupted")
	}
	return k.SecretStore.Delete(name)
}

func TestProfileRotationRecovery(t *testing.T) {
	for _, stop := range []string{"staged", "published", "promoted", "success"} {
		t.Run(stop, func(t *testing.T) {
			h, secure, root := testProfile(t)
			publishProfile(t, h)
			ctx := t.Context()
			s := h.profiles.current.Load()
			id := s.principal.ProfileID
			dir := filepath.Join(root, "memory", "v2", id)
			profileRequest(t, h, "grant")
			first := profileTool(t, h, "write", createNote)
			create := `{"path":"memories/topics/test.md","requestId":"request_000000002","content":"trash-private-value","ifRevision":0}`
			profileTool(t, h, "write", create)
			del := json.RawMessage(`{"path":"memories/topics/test.md","requestId":"request_000000003","ifRevision":3}`)
			if err := s.store.Approve(s.principal, "memory_delete", del); err != nil {
				t.Fatal(err)
			}
			raw, err := s.store.Run(ctx, s.principal, "memory_delete", del)
			var result struct {
				DeleteID string `json:"deleteId"`
			}
			if err != nil || json.Unmarshal(raw, &result) != nil || result.DeleteID == "" {
				t.Fatal("trash setup")
			}
			slot := "memory.v2." + id
			pending := "memory.v2.next." + id
			old, _, _ := secure.Get(slot)
			before, _ := os.ReadFile(filepath.Join(dir, "HEAD"))
			h = restartProfile(t, root, id, &interruptedKeys{secure, stop})
			if res := h.ProfileData(ctx, host.ProfileRequest{Action: "rotateKey", Session: s.principal.SessionID}).(memory.Object); res["code"] != "FORBIDDEN" {
				t.Fatal("wrong session")
			}
			if got := profileRequest(t, h, "rotateKey"); (got["ok"] == true) != (stop == "success") {
				t.Fatal(got)
			}
			after, _ := os.ReadFile(filepath.Join(dir, "HEAD"))
			next, present, _ := secure.Get(pending)
			if bytes.Equal(before, after) != (stop == "staged") || present != (stop != "success") {
				t.Fatal("missed fault")
			}
			// Checkpoint can read either slot without mutating the keychain.
			check := memory.New(root, checkpointKeys{secure})
			if err := check.Recover(ctx, s.principal); err != nil {
				t.Fatal(err)
			}
			if _, ok, _ := secure.Get(pending); ok != present {
				t.Fatal("checkpoint retired a key")
			}
			h = restartProfile(t, root, id, secure)
			current := h.profiles.current.Load()
			if !current.primary.Load() || current.alias != s.alias || profileRequest(t, h, "grant")["ok"] != true {
				t.Fatal("recovery")
			}
			key, _, _ := secure.Get(slot)
			if _, ok, _ := secure.Get(pending); ok || (key == old) != (stop == "staged") {
				t.Fatal("slot recovery")
			}
			if key != old {
				previous := config.NewMemorySecretStore()
				previous.Set(slot, old)
				if memory.New(root, checkpointKeys{previous}).Status(ctx, s.principal)["code"] != "LOCKED" {
					t.Fatal("old key opened new HEAD")
				}
			}
			if profileTool(t, h, "write", createNote)["revision"] != first["revision"] || profileTool(t, h, "read", `{"path":"memories/notes.md"}`)["content"] != testNote {
				t.Fatal("replay")
			}
			if current.store.Restore(ctx, current.principal, result.DeleteID)["ok"] != true || len(profileTool(t, h, "search", `{"query":"trash-private"}`)["items"].([]any)) != 1 {
				t.Fatal("restore/search")
			}
			profileTool(t, h, "append", `{"path":"memories/notes.md","requestId":"request_000000004","ifRevision":2,"content":"later"}`)
			if err = filepath.WalkDir(dir, func(name string, d os.DirEntry, e error) error {
				if e != nil || d.IsDir() {
					return e
				}
				data, e := os.ReadFile(name)
				for _, secret := range []string{testNote, "trash-private-value", old, next, key} {
					if secret != "" && bytes.Contains(data, []byte(secret)) {
						t.Fatal("plaintext on disk")
					}
				}
				return e
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
