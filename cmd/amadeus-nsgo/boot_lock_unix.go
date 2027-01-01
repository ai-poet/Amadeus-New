//go:build unix

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockBootWriter(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func bootLockBusy(err error) bool { return err == unix.EWOULDBLOCK }
