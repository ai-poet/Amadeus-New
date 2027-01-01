package session

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
	"github.com/ai-poet/amadeus-system-new/core/omni"
)

func TestSessionDiagnosticsKeepUpstreamMessageInUIOnly(t *testing.T) {
	const marker = "SECRET_MARKER_12345"
	var buf bytes.Buffer
	store := diag.NewStore(t.TempDir())
	if err := store.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	diag.SetOutput(&buf)
	diag.SetStore(store)
	defer func() { diag.SetOutput(nil); diag.SetStore(nil); _ = store.Clear() }()
	qwenTurnDetectionForConfig(map[string]any{"threshold": marker, "prefix_padding_ms": marker, "silence_duration_ms": marker})
	var ui string
	s := &OmniSession{callbacks: OmniCallbacks{UpstreamError: func(msg string) { ui = msg }}}
	s.handleEvent(&omni.ErrorEvent{EventID: marker, Error: omni.ErrorDetail{Type: "invalid_request_error", Code: marker, Message: "正文 " + marker + " https://example.invalid/" + marker, Param: "/private/" + marker}})
	if !strings.Contains(ui, "正文 "+marker) {
		t.Fatalf("user-visible error was lost: %q", ui)
	}
	data, err := store.Export()
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{buf.String(), string(data)} {
		if strings.Contains(out, marker) || strings.Contains(out, "正文") || !strings.Contains(out, "upstream_error") || strings.Count(out, "invalid_") != 3 {
			t.Fatalf("unexpected diagnostics %q", out)
		}
	}
}
