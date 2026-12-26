package main

import (
	"os"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func mustReadFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNavDispatcherNormalizesAndTracksPending(t *testing.T) {
	d := newNavDispatcher()
	for _, bad := range []string{"", "  ", "reminders", "https://evil.example/x", "//evil.example/x", "/a\nb"} {
		d.set(bad)
		if got := d.current(); got != "" {
			t.Fatalf("set(%q) must be rejected, pending=%q", bad, got)
		}
	}
	d.set("/reminders")
	if got := d.current(); got != "/reminders" {
		t.Fatalf("pending=%q, want /reminders", got)
	}
	if d.clear("/system") {
		t.Fatal("ack for another path must not clear the pending path")
	}
	if d.current() != "/reminders" {
		t.Fatal("pending path was cleared by a mismatched ack")
	}
	if !d.clear("/reminders") {
		t.Fatal("matching ack must clear the pending path")
	}
	if d.current() != "" {
		t.Fatal("pending path not cleared")
	}
}

func TestNavDispatcherHandleMessage(t *testing.T) {
	d := newNavDispatcher()
	d.set("/reminders")
	if d.handleMessage(`{"id":"1","op":"notify","args":{"body":"x"}}`) {
		t.Fatal("bridge request must not be treated as a nav ack")
	}
	if d.current() != "/reminders" {
		t.Fatal("bridge request cleared the pending path")
	}
	if !d.handleMessage(`{"op":"amadeus.navigate.ack","args":{"path":"/reminders"}}`) {
		t.Fatal("ack not recognized")
	}
	if d.current() != "" {
		t.Fatal("ack did not clear the pending path")
	}
	d.set("/reminders")
	for _, bad := range []string{
		`{"op":"amadeus.navigate.ack","args":{}}`,
		`{"op":"amadeus.navigate.ack","args":{"path":""}}`,
		`{"op":"amadeus.navigate.ack","args":{"path":"//bad"}}`,
		`{"op":"amadeus.navigate.ack","args":{"path":"/system"}}`,
	} {
		if !d.handleMessage(bad) {
			t.Fatalf("%s should be recognized as an ack", bad)
		}
		if d.current() != "/reminders" {
			t.Fatalf("%s must not clear the pending path (pending=%q)", bad, d.current())
		}
	}
	if !d.handleMessage(`{"op":"amadeus.navigate.ack","args":{"path":"/reminders"}}`) || d.current() != "" {
		t.Fatal("matching ack must clear the pending path")
	}
}

func TestNavigationScriptEscapesPath(t *testing.T) {
	script := navigationScript(`/reminders"x`)
	if !strings.Contains(script, `window.dispatchEvent(new CustomEvent("amadeus:navigate"`) {
		t.Fatalf("script missing navigate dispatch: %s", script)
	}
	if strings.Contains(script, `"/reminders"x"`) {
		t.Fatalf("path not escaped: %s", script)
	}
	if !strings.Contains(script, `__AMADEUS_PENDING_NAV__`) {
		t.Fatalf("script missing pending nav stash: %s", script)
	}
}

func TestNavSendUsesInjectJavaScript(t *testing.T) {
	src := mustReadFile(t, "nav.go")
	for _, line := range strings.Split(src, "\n") {
		code := line
		if i := strings.Index(code, "//"); i >= 0 {
			code = code[:i]
		}
		if strings.Contains(code, ".Evaluate(") {
			t.Fatalf("nav.go must not call Ref.Evaluate: %s", line)
		}
	}
	if !strings.Contains(src, "ref.InjectJavaScript(") {
		t.Fatal("nav.go must inject the navigation script via Ref.InjectJavaScript")
	}
}

var _ = core.Ref{}
