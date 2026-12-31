//go:build unix

package memory

import (
	"golang.org/x/sys/unix"
	"os"
)

func lock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
func syncDir(r *os.Root, dir string) error {
	f, e := r.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
