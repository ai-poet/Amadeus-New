package host

import (
	"encoding/json"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/internal/diag"
)

func TestPolicyDiagnosticsOmitProfileAndDecision(t *testing.T) {
	s := diag.NewStore(t.TempDir())
	if err := s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	diag.SetStore(s)
	defer func() { diag.SetStore(nil); _ = s.Clear() }()
	broker := NewPermissionBroker("android", nil, nil, nil)
	if err := broker.BeginSession("SECRET_MARKER_12345", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := broker.SetPolicy(t.Context(), PolicyUpdate{"clipboard", "off", 0}, true); err != nil {
		t.Fatal(err)
	}
	data, err := s.Export()
	var fields map[string]any
	if err != nil || json.Unmarshal(data, &fields) != nil || len(fields) != 5 || fields["ts"] == nil || fields["build"] != "unknown" || fields["platformClass"] != "unknown" || fields["phase"] != "permission" || fields["reason"] != "policy_changed" {
		t.Fatalf("policy diagnostics %q %v", data, err)
	}
}
