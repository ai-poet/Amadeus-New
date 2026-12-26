//go:build windows

package main

import (
	"errors"
	"syscall"
)

// wsaEADDRINUSE is Winsock's WSAEADDRINUSE (10048).
const wsaEADDRINUSE syscall.Errno = 10048

// addrInUseErrno reports whether err is the Windows address-in-use error.
func addrInUseErrno(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, wsaEADDRINUSE)
}
