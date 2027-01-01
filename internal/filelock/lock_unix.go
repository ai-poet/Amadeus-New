//go:build unix

package filelock

import (
	"golang.org/x/sys/unix"
	"os"
)

func Lock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
func SyncDir(r *os.Root, dir string) error {
	f, e := r.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
