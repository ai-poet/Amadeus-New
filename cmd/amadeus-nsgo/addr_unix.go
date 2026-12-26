//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// addrInUseErrno reports whether err is an EADDRINUSE-family errno on POSIX.
func addrInUseErrno(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}
