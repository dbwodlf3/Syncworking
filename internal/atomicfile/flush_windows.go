package atomicfile

import (
	"errors"

	"golang.org/x/sys/windows"
)

// Some network and user-space file systems cannot flush.
func cannotFlush(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}

// FlushDirectory has nothing to do. NTFS writes names in order by itself.
func FlushDirectory(string) {}

// Windows does not rename or replace a file while another program has it open,
// such as the sync engine or a virus scanner. They need only a moment.
func inUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
