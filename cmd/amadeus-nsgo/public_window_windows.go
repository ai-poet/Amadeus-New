package main

import (
	"context"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ai-poet/amadeus-system-new/core/host"
)

var (
	publicUser32     = windows.NewLazySystemDLL("user32.dll")
	publicForeground = publicUser32.NewProc("GetForegroundWindow")
	publicProcess    = publicUser32.NewProc("GetWindowThreadProcessId")
	publicFocus      = publicUser32.NewProc("SetForegroundWindow")
	publicVisible    = publicUser32.NewProc("IsWindowVisible")
)

func identifyWindow(hwnd uintptr) host.WindowIdentity {
	if visible, _, _ := publicVisible.Call(hwnd); hwnd == 0 || visible == 0 {
		return host.WindowIdentity{}
	}
	var pid uint32
	publicProcess.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return host.WindowIdentity{}
	}
	defer windows.CloseHandle(proc)
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(proc, &created, &exited, &kernel, &user) != nil {
		return host.WindowIdentity{}
	}
	return host.WindowIdentity{Window: uint64(hwnd), PID: uint64(pid), Created: uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)}
}

// One foreground sample after the explicit selection countdown. No hooks,
// enumeration, screen reads or title lookup.
func (h *ScopeHost) SelectWindow(ctx context.Context) (host.WindowIdentity, error) {
	select {
	case <-ctx.Done():
		return host.WindowIdentity{}, ctx.Err()
	case <-time.After(4 * time.Second):
	}
	hwnd, _, _ := publicForeground.Call()
	target := identifyWindow(hwnd)
	if target.PID == uint64(os.Getpid()) {
		return host.WindowIdentity{}, nil
	}
	return target, nil
}
func (h *ScopeHost) FocusWindow(ctx context.Context, target host.WindowIdentity) (bool, error) {
	if h.contactBusy() {
		return false, nil
	}
	source, _, _ := publicForeground.Call()
	if identifyWindow(source).PID != uint64(os.Getpid()) || identifyWindow(uintptr(target.Window)) != target {
		return false, nil
	}
	current, _, _ := publicForeground.Call()
	if source != current || ctx.Err() != nil {
		return false, nil
	}
	ok, _, _ := publicFocus.Call(uintptr(target.Window))
	return ok != 0, nil
}
