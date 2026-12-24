//go:build !windows

package atomicfile

import (
	"errors"
	"os"
	"syscall"
)

// Some network and user-space file systems cannot flush.
func cannotFlush(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL)
}

// FlushDirectory waits until the names in a directory are on the disk. The new
// name of a file belongs to its directory.
func FlushDirectory(name string) {
	if dir, err := os.Open(name); err == nil {
		_ = dir.Sync()
		dir.Close()
	}
}

func inUse(error) bool { return false }
