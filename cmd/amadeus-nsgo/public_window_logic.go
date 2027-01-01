package main

import (
	"context"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

type windowOps struct {
	selfPID       uint64
	busy          func() bool
	foreground    func() uintptr
	identify      func(uintptr) host.WindowIdentity
	setForeground func(uintptr) bool
}

func validWindow(hwnd uintptr, id host.WindowIdentity) bool {
	return hwnd != 0 && uint64(hwnd) == id.Window && id.PID != 0 && id.Created != 0
}

// Sample once, after the countdown. No hooks, enumeration or title lookup.
func selectWindow(ctx context.Context, ops windowOps, delay time.Duration) (host.WindowIdentity, error) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return host.WindowIdentity{}, ctx.Err()
	case <-timer.C:
	}
	if err := ctx.Err(); err != nil {
		return host.WindowIdentity{}, err
	}
	hwnd := ops.foreground()
	target := ops.identify(hwnd)
	if !validWindow(hwnd, target) || target.PID == ops.selfPID || ctx.Err() != nil {
		return host.WindowIdentity{}, ctx.Err()
	}
	return target, nil
}

func focusWindow(ctx context.Context, ops windowOps, target host.WindowIdentity) bool {
	hwnd := uintptr(target.Window)
	if ctx.Err() != nil || !validWindow(hwnd, target) || target.PID == ops.selfPID || ops.busy() {
		return false
	}
	source := ops.foreground()
	owner := ops.identify(source)
	if !validWindow(source, owner) || owner.PID != ops.selfPID || ops.identify(hwnd) != target {
		return false
	}
	return !ops.busy() && source == ops.foreground() && ctx.Err() == nil && ops.setForeground(hwnd)
}
