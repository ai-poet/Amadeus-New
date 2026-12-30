package platform

import "testing"

func TestParseDeepLinkPath(t *testing.T) {
	cases := []struct {
		raw      string
		wantPath string
		wantOK   bool
	}{
		{"amadeus://chat", "/chat", true},
		{"amadeus://stage", "/chat", true},
		{"amadeus://focus", "/chat", true},
		{"amadeus://voice", "/voice", true},
		{"amadeus://reminders", "/reminders", true},
		{"amadeus://system", "/system", true},
		{"amadeus://history", "/history", true},
		{"amadeus://settings", "/settings", true},
		{"amadeus://permissions", "/permissions", true},
		{"amadeus:///chat", "/chat", true},
		// Call links stay owned by ParseCallLink.
		{"amadeus://call?source=amadeus&message=hi", "", false},
		// Unknown hosts or non-amadeus schemes are rejected.
		{"amadeus://unknown-route", "", false},
		{"https://amadeus.example/chat", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		got, ok := ParseDeepLinkPath(tc.raw)
		if ok != tc.wantOK || got != tc.wantPath {
			t.Errorf("ParseDeepLinkPath(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.wantPath, tc.wantOK)
		}
	}
}

func TestNativeBridgeDeduplicatesRapidDuplicateIncomingCalls(t *testing.T) {
	b := NewNativeBridge(nil)
	got := 0
	b.OnIncomingCall(func(IncomingCall) { got++ })

	call := IncomingCall{Source: "amadeus", AlarmID: "amadeus:callme", Message: "喂？"}
	b.deliverIncomingCall(call)
	b.deliverIncomingCall(call)
	if got != 1 {
		t.Fatalf("C11: duplicate rapid incoming calls delivered %d times, want 1", got)
	}
	// A distinct call is still delivered immediately.
	b.deliverIncomingCall(IncomingCall{Source: "alarm", AlarmID: "alarm-2", Message: "起床了"})
	if got != 2 {
		t.Fatalf("distinct incoming call should be delivered, got %d", got)
	}
}
