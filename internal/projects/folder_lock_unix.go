//go:build !windows

package projects

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func lockFolderFile(f *os.File) error {
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
