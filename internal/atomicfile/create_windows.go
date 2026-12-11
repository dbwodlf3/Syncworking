package atomicfile

import "golang.org/x/sys/windows"

func publishNew(from, to string) error {
	// Without MOVEFILE_REPLACE_EXISTING a competing file wins. This also
	// works on Windows volumes that do not support hard links.
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, target, 0)
}
