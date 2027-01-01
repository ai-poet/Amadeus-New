//go:build windows

package main

import (
	"os"
	"testing"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

func TestWindowsWindowOps(t *testing.T) {
	var _ host.WindowBackend = (*ScopeHost)(nil)
	ops := (&ScopeHost{}).windowOps()
	if ops.selfPID != uint64(os.Getpid()) || ops.identify(0) != (host.WindowIdentity{}) {
		t.Fatal("invalid Windows identity")
	}
	// Exercise the adapter without depending on desktop ownership or stealing focus.
	ops.foreground = func() uintptr { return 1 }
	ops.identify = func(hwnd uintptr) host.WindowIdentity {
		return host.WindowIdentity{Window: uint64(hwnd), PID: ops.selfPID, Created: 1}
	}
	if got, err := selectWindow(t.Context(), ops, 0); err != nil || got.Window != 0 {
		t.Fatal("accepted self")
	}
}
