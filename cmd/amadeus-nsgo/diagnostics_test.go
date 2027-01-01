package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/ai-poet/amadeus-system-new/core/diag"
	"github.com/ai-poet/amadeus-system-new/core/host"
)

func TestFatalDiagnostics(t *testing.T) {
	const marker = "SECRET_MARKER_12345"
	if arg := os.Getenv("AMADEUS_TEST_FATAL_ARG"); arg != "" {
		os.Args = []string{"/private/" + marker, arg}
		main()
		return
	}
	for arg, reason := range map[string]string{
		"-" + marker:         "invalid_flags",
		"-no-tray=" + marker: "invalid_flags",
		"-cloud-url=https://user:" + marker + "@example.invalid": "invalid_cloud_override",
		"-cloud-ws=file:///private/" + marker:                    "invalid_cloud_override",
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFatalDiagnostics$")
		cmd.Env = append(os.Environ(), "AMADEUS_TEST_FATAL_ARG="+arg)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		var exit *exec.ExitError
		if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 2 || stdout.Len() != 0 || stderr.String() != fmt.Sprintf("CRASH {\"phase\":\"boot\",\"reason\":%q}\n", reason) {
			t.Errorf("unexpected fatal output: %v stdout=%q stderr=%q", err, &stdout, &stderr)
		}
	}
}

func TestLocalDiagnosticsBootAndBridge(t *testing.T) {
	const marker = "SECRET_MARKER_12345"
	root := filepath.Join(t.TempDir(), marker)
	var out bytes.Buffer
	diag.Configure(appBuild, host.CurrentPlatform(), &out)
	defer func() { diag.SetStore(nil); diag.Configure("", "", nil) }()
	disabled := configureDiagnostics(root, false)
	warnIfExposed(marker + ":123")
	if disabled.Enabled() {
		t.Fatal("new installs must opt in")
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote by default", err)
	}
	s := configureDiagnostics(root, true)
	defer s.Clear()
	if !s.Enabled() {
		t.Fatal("opt-in ignored")
	}
	warnIfExposed(marker + ":123")
	bridge := host.NewBridge(host.BridgeOptions{OnLog: diag.Callback("bridge")})
	bridge.HandleMessage("https://"+marker+".invalid", "body "+marker)
	bridge.HandleMessage("http://localhost:8080", marker)
	diag.Callback("screen")("com.example.app", marker)
	view := newRoot("http://localhost:8080/"+marker, "")(nil).(core.WebView)
	view.OnError(fmt.Errorf("%s: %w", marker, core.ErrWebProcessGone))
	view.OnError(errors.New(marker))
	path := filepath.Join(root, "diagnostics", "events.jsonl")
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := s.Export()
	if err != nil || !bytes.Equal(disk, data) {
		t.Fatal("file and export differ", err)
	}
	for _, b := range []string{out.String(), string(disk)} {
		if strings.Contains(b, marker) || strings.Contains(b, "com.example.app") {
			t.Fatalf("leak %q", b)
		}
		for _, want := range []string{`"build":"` + appBuild + `"`, `"platformClass":"` + host.CurrentPlatform() + `"`, "unauthenticated_non_loopback", "origin_denied", "invalid_json", "renderer_ended", "load_failed"} {
			if !strings.Contains(b, want) {
				t.Errorf("missing %q in %q", want, b)
			}
		}
	}
}

func TestDiagnosticsSettings(t *testing.T) {
	const local, remote = "http://localhost:8080", "https://outside.test"
	s := configureDiagnostics(t.TempDir(), false)
	defer func() { diag.SetStore(nil); _ = s.Clear() }()
	call := func(role, origin, proof, args string, ok bool) string {
		t.Helper()
		b := host.NewBridge(host.BridgeOptions{Role: role, UIProof: "proof", Diagnostics: s, AllowedOrigins: []string{local, remote}})
		raw, _ := b.HandleMessage(origin, fmt.Sprintf(`{"op":"diagnostics.local","id":"1","uiProof":%q,"args":%s}`, proof, args))
		var res struct {
			OK     bool
			Result struct {
				Enabled bool
				Events  string
			}
		}
		if json.Unmarshal(raw, &res) != nil || res.OK != ok || ok && res.Result.Enabled != s.Enabled() || bytes.Contains(raw, []byte("SECRET_MARKER")) {
			t.Fatal("unexpected response")
		}
		return res.Result.Events
	}
	ui := func(args string) string { return call("main", local, "proof", args, true) }
	const enable = `{"action":"setEnabled","enabled":true}`
	call("pet", local, "proof", enable, false)
	call("main", remote, "proof", enable, false)
	call("main", local, "", enable, false)
	call("main", local, "proof", `{"action":"setEnabled","enabled":true,"url":"SECRET_MARKER"}`, false)
	call("main", local, "proof", `{"action":"status","action":"clear"}`, false)
	if ui(`{"action":"status"}`) != "" || s.Enabled() {
		t.Fatal("unexpected opt-in")
	}
	ui(enable)
	diag.Callback("call")("timeout", "SECRET_MARKER")
	diag.Callback("screen")("SECRET_MARKER")
	preview := ui(`{"action":"preview"}`)
	if !strings.Contains(preview, "timeout") || strings.Contains(preview, "build") || preview != ui(`{"action":"export"}`) {
		t.Fatal("bad snapshot")
	}
	for _, op := range []string{`{"action":"clear"}`, `{"action":"setEnabled","enabled":false}`} {
		ui(op)
		if s.Enabled() {
			t.Fatal("still collecting")
		}
		diag.Warn("screen", "timeout")
		ui(enable)
		if ui(`{"action":"export"}`) != "" {
			t.Fatal("backfill")
		}
		diag.Warn("call", "timeout")
	}
}
