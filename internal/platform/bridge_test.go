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

func TestParseCallLinkAnsweredFlag(t *testing.T) {
	c1, ok := ParseCallLink("amadeus://call?source=amadeus&alarmId=amadeus:callme&message=hi&answered=1")
	if !ok || !c1.Answered || c1.Source != "amadeus" || c1.AlarmID != "amadeus:callme" || c1.Message != "hi" {
		t.Fatalf("ParseCallLink(answered=1) = (%+v, %v)", c1, ok)
	}
	c2, ok := ParseCallLink("amadeus://call?source=alarm&answered=true")
	if !ok || !c2.Answered {
		t.Fatalf("ParseCallLink(answered=true) = (%+v, %v)", c2, ok)
	}
	c3, ok := ParseCallLink("amadeus://call?source=alarm&message=ring")
	if !ok || c3.Answered {
		t.Fatalf("ParseCallLink(no answered) = (%+v, %v), want Answered=false", c3, ok)
	}
}

func TestNativeBridgeAnsweredCallIdempotencyAndColdStartDedup(t *testing.T) {
	b := NewNativeBridge(nil)
	var received []IncomingCall
	b.OnIncomingCall(func(c IncomingCall) { received = append(received, c) })

	// 1. Unanswered ring arrives first, then user answers on lock screen -> both transitions allowed.
	ring := IncomingCall{Source: "amadeus", AlarmID: "amadeus:callme", Message: "喂？", Answered: false}
	ans := IncomingCall{Source: "amadeus", AlarmID: "amadeus:callme", Message: "喂？", Answered: true}
	b.deliverIncomingCall(ring)
	b.deliverIncomingCall(ans)
	if len(received) != 2 || received[0].Answered || !received[1].Answered {
		t.Fatalf("C11: expected ring then answered transition, got %+v", received)
	}

	// 2. Once answered, duplicate answered delivery AND stale unanswered ring for same call MUST be suppressed.
	b.deliverIncomingCall(ans)
	b.deliverIncomingCall(ring)
	if len(received) != 2 {
		t.Fatalf("C11: answered call must suppress duplicate answered & stale ring, got %d deliveries: %+v", len(received), received)
	}

	// 3. A distinct new call still dispatches cleanly.
	other := IncomingCall{Source: "alarm", AlarmID: "alarm-99", Message: "起床了", Answered: true}
	b.deliverIncomingCall(other)
	if len(received) != 3 {
		t.Fatalf("C11: distinct new call should deliver, got %d", len(received))
	}

	// 4. Cold-start pendingCall captured before OnIncomingCall handler registers must also
	// deduplicate any duplicate warm delivery of the same answered call.
	cold := NewNativeBridge(nil)
	coldCall := IncomingCall{Source: "amadeus", AlarmID: "amadeus:callme", Message: "冷启动接听", Answered: true}
	cold.deliverIncomingCall(coldCall) // buffered into pendingCall while callHandlers is empty
	coldCount := 0
	cold.OnIncomingCall(func(IncomingCall) { coldCount++ })
	cold.deliverIncomingCall(coldCall) // duplicate warm replay after cold launch
	cold.deliverIncomingCall(IncomingCall{Source: "amadeus", AlarmID: "amadeus:callme", Message: "冷启动接听", Answered: false})
	if coldCount != 1 {
		t.Fatalf("C11: cold-start answered call replayed %d times, want 1", coldCount)
	}
}
