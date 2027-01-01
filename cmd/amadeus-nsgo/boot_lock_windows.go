package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockBootWriter(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

func bootLockBusy(err error) bool { return err == windows.ERROR_LOCK_VIOLATION }
