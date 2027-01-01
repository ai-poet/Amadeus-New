package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/memory"
)

type mcpKeys struct{}

func (mcpKeys) Key(context.Context, string) ([]byte, error) { return make([]byte, 32), nil }
func TestMemoryRegistry(t *testing.T) {
	reg := NewRegistry()
	enabled := true
	dir := t.TempDir()
	store := memory.New(dir, mcpKeys{})
	RegisterMemoryTools(reg, store, GateFunc(func() bool { return enabled }))
	if len(reg.List()) != 7 {
		t.Fatal(reg.List())
	}
	for _, tool := range reg.List() {
		if e := ValidateTool(tool); e != nil {
			t.Fatal(e)
		}
		if strings.Contains(string(tool.InputSchema), "$ref") || strings.Contains(string(tool.InputSchema), "additionalProperties") {
			t.Fatal(tool)
		}
	}
	p := memory.Principal{ProfileID: "profile_12345678", Actor: "model", SessionID: "test"}
	ctx := WithMemoryPrincipal(t.Context(), p)
	check := func(c context.Context, op, raw, want string) {
		t.Helper()
		r, e := reg.Call(c, "memory_"+op, []byte(raw))
		var body memory.Object
		text := ResultText(r)
		if e != nil || json.Unmarshal([]byte(text), &body) != nil || r.IsError != (want != "") || body["ok"] != (!r.IsError) || r.IsError && body["code"] != want || strings.Contains(text, dir) {
			t.Fatalf("%s want %s got %v %v", op, want, e, text)
		}
	}
	check(t.Context(), "list", "{}", "FORBIDDEN")
	check(ctx, "list", `{"limit":1,"limit":2}`, "INVALID_ARGUMENT")
	check(ctx, "list", `{"limit":1,"lim\u0069t":2}`, "INVALID_ARGUMENT")
	check(ctx, "list", `{"limit":1.1}`, "INVALID_ARGUMENT")
	check(ctx, "read", `{"path":"memories/notes.md","agent_id":"x"}`, "INVALID_ARGUMENT")
	check(ctx, "list", strings.Repeat(" ", 512<<10)+"{}", "TOO_LARGE")
	check(ctx, "delete", "{}", "INVALID_ARGUMENT")
	check(ctx, "delete", `{"agent_id":"x"}`, "INVALID_ARGUMENT")
	check(ctx, "delete", `{"path":"memories/notes.md","ifRevision":1,"requestId":"request_12345678"}`, "PATH_DENIED")
	check(ctx, "write", `{"path":"memories/topics/x.md","ifRevision":0,"requestId":"request_12345678","content":"important"}`, "")
	check(ctx, "write", `{"content":"important","requestId":"request_12345678","path":"memories/topics/x.md","ifRevision":0}`, "")
	check(ctx, "write", `{"content":"changed","requestId":"request_12345678","path":"memories/topics/x.md","ifRevision":0}`, "CONFLICT")
	check(ctx, "read", `{"path":"memories/topics/x.md"}`, "")
	check(ctx, "list", "{}", "")
	check(ctx, "search", `{"query":"important"}`, "")
	del := `{"path":"memories/topics/x.md","ifRevision":1,"requestId":"request_12345678"}`
	check(ctx, "delete", strings.TrimSuffix(del, "}")+`,"confirm":true}`, "INVALID_ARGUMENT")
	check(ctx, "delete", del, "NEED_CONFIRMATION")
	if e := store.Approve(p, "memory_delete", []byte(del)); e != nil {
		t.Fatal(e)
	}
	check(ctx, "delete", del, "")
	enabled = false
	if len(reg.List()) != 0 {
		t.Fatal("permission gate")
	}
	check(ctx, "read", `{"path":"memories/topics/x.md"}`, "FORBIDDEN")
}
