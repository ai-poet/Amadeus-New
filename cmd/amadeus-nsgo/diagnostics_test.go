package main

import (
	"bytes"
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
