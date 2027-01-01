package host

import (
	"context"
	"strings"
	"testing"
)

type profileFake struct{ fakeBackend }

func (*profileFake) ProfileData(ctx context.Context, q ProfileRequest) any { return q.Action }
func TestProfileLocalOnly(t *testing.T) {
	b := NewBridge(BridgeOptions{Host: &profileFake{}, Role: "main", UIProof: "proof", AllowedOrigins: []string{"http://localhost:123", "https://outside.test"}})
	for _, tc := range []struct {
		origin, proof, args string
		ok                  bool
	}{
		{"http://localhost:123", "proof", `{"action":"status"}`, true},
		{"http://localhost:123", "", `{"action":"status"}`, false},
		{"https://outside.test", "proof", `{"action":"status"}`, false},
		{"http://localhost:123", "proof", `{"action":"status","subject":"other"}`, false},
		{"http://localhost:123", "proof", `{"action":"status","action":"grant"}`, false},
		{"http://localhost:123", "proof", `{"action":"` + strings.Repeat("x", 65536) + `"}`, false},
	} {
		res, _ := b.HandleMessage(tc.origin, `{"id":"1","uiProof":"`+tc.proof+`","op":"profile.data","args":`+tc.args+`}`)
		if strings.Contains(string(res), `"ok":true`) != tc.ok {
			t.Fatal(string(res))
		}
	}
}

func TestProfileDenialFirst(t *testing.T) {
	b := NewPermissionBroker("linux", nil, nil, nil)
	b.denied[scopeKey{Session: b.session, Ability: "memory.local"}] = true
	if b.MemoryEnabled() {
		t.Fatal("denied")
	}
	clear(b.denied)
	for _, value := range []string{"ask", "off"} {
		b.policies["memory.local"] = policy{Value: value}
		if b.MemoryEnabled() {
			t.Fatal(value)
		}
	}
}

type profileCapture struct {
	fakeBackend
	last ProfileRequest
}

func (h *profileCapture) ProfileData(_ context.Context, q ProfileRequest) any {
	h.last = q
	return true
}
func TestProfileWire(t *testing.T) {
	h := &profileCapture{}
	b := NewBridge(BridgeOptions{Host: h, Role: "main", UIProof: "proof", AllowedOrigins: []string{"http://localhost:123"}})
	send := func(args string) {
		t.Helper()
		res, _ := b.HandleMessage("http://localhost:123", `{"id":"1","uiProof":"proof","op":"profile.data","args":`+args+`}`)
		if !strings.Contains(string(res), `"ok":true`) {
			t.Fatalf("bridge refused %s", res)
		}
	}
	send(`{"action":"read","tool":"memory_read","input":{"path":"memories/user.md"}}`)
	if string(h.last.Input) != `{"path":"memories/user.md"}` {
		t.Fatalf("input: %s", h.last.Input)
	}
	send(`{"action":"chunk","migration":{"migrationId":"id","index":0,"count":1,"sha256":"sum","data":"` + strings.Repeat("YWJj", 14336) + `"}}`)
	if string(h.last.Migration.Data) != strings.Repeat("abc", 14336) {
		t.Fatal("invalid binary chunk")
	}
}
