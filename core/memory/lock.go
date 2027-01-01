package memory

import (
	"os"

	"github.com/ai-poet/amadeus-system-new/internal/filelock"
)

func lock(f *os.File) error                { return filelock.Lock(f) }
func syncDir(r *os.Root, dir string) error { return filelock.SyncDir(r, dir) }
