package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func TestSelectWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		target := host.WindowIdentity{Window: 2, PID: 3, Created: 4}
		samples := 0
		ops := windowOps{
			selfPID:    1,
			foreground: func() uintptr { samples++; return 2 },
			identify:   func(uintptr) host.WindowIdentity { return target },
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if got, err := selectWindow(ctx, ops, 4*time.Second); err != context.DeadlineExceeded || got.Window != 0 || samples != 0 {
			t.Fatal("cancelled countdown sampled the desktop")
		}
		start := time.Now()
		if got, err := selectWindow(t.Context(), ops, 4*time.Second); err != nil || got != target || samples != 1 || time.Since(start) != 4*time.Second {
			t.Fatal("expected one sample after countdown")
		}
		for _, invalid := range []host.WindowIdentity{{}, {Window: 2, PID: 1, Created: 4}, {Window: 2, PID: 3}, {Window: 2, Created: 4}, {Window: 3, PID: 3, Created: 4}} {
			ops.identify = func(uintptr) host.WindowIdentity { return invalid }
			if got, err := selectWindow(t.Context(), ops, 0); err != nil || got != (host.WindowIdentity{}) {
				t.Fatal("accepted invisible, self or invalid window")
			}
		}
	})
}

func TestFocusWindow(t *testing.T) {
	self := host.WindowIdentity{Window: 1, PID: 10, Created: 100}
	target := host.WindowIdentity{Window: 2, PID: 20, Created: 200}
	for _, tc := range []struct {
		name        string
		change      func(*windowOps, context.CancelFunc)
		wantCalls   int
		wantSuccess bool
	}{
		{"busy or focusing", func(o *windowOps, _ context.CancelFunc) { o.busy = func() bool { return true } }, 0, false},
		{"busy during check", func(o *windowOps, _ context.CancelFunc) { n := 0; o.busy = func() bool { n++; return n > 1 } }, 0, false},
		{"foreign foreground", func(o *windowOps, _ context.CancelFunc) { o.foreground = func() uintptr { return 2 } }, 0, false},
		{"lost foreground", func(o *windowOps, _ context.CancelFunc) {
			var n uintptr
			o.foreground = func() uintptr { n++; return n }
		}, 0, false},
		{"cancel during check", func(o *windowOps, cancel context.CancelFunc) { o.foreground = func() uintptr { cancel(); return 1 } }, 0, false},
		{"denied by system", nil, 1, false},
		{"success", nil, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			current := target
			calls := 0
			ops := windowOps{
				selfPID: self.PID, busy: func() bool { return false }, foreground: func() uintptr { return 1 },
				identify: func(hwnd uintptr) host.WindowIdentity {
					if hwnd == 1 {
						return self
					}
					return current
				},
				setForeground: func(hwnd uintptr) bool {
					calls++
					if hwnd != 2 {
						t.Fatal("wrong window")
					}
					return tc.wantSuccess
				},
			}
			for _, invalid := range []host.WindowIdentity{{}, {Window: 3, PID: 20, Created: 200}, {Window: 2, PID: 21, Created: 200}, {Window: 2, PID: 20, Created: 201}} {
				current = invalid
				if focusWindow(ctx, ops, target) || calls != 0 {
					t.Fatal("accepted missing or reused window")
				}
			}
			current = target
			if tc.change != nil {
				tc.change(&ops, cancel)
			}
			if focusWindow(ctx, ops, target) != tc.wantSuccess || calls != tc.wantCalls {
				t.Fatal("unexpected foreground result or retry")
			}
		})
	}
}
