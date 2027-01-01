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
	if thread, _, _ := publicProcess.Call(hwnd, uintptr(unsafe.Pointer(&pid))); thread == 0 || pid == 0 {
		return host.WindowIdentity{}
	}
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

func (h *ScopeHost) windowOps() windowOps {
	return windowOps{
		selfPID: uint64(os.Getpid()),
		busy:    h.contactBusy,
		foreground: func() uintptr {
			hwnd, _, _ := publicForeground.Call()
			return hwnd
		},
		identify: identifyWindow,
		setForeground: func(hwnd uintptr) bool {
			ok, _, _ := publicFocus.Call(hwnd)
			return ok != 0
		},
	}
}

func (h *ScopeHost) SelectWindow(ctx context.Context) (host.WindowIdentity, error) {
	return selectWindow(ctx, h.windowOps(), 4*time.Second)
}

func (h *ScopeHost) FocusWindow(ctx context.Context, target host.WindowIdentity) (bool, error) {
	return focusWindow(ctx, h.windowOps(), target), nil
}
