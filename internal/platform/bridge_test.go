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
