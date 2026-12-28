package realpath

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// filepath.EvalSymlinks does not follow junctions and mounted volumes. Windows
// names the place that it reached when it opened the path.
func resolve(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", &os.PathError{Op: "resolve", Path: path, Err: err}
	}
	open := func(flags uint32) (windows.Handle, error) {
		return windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|flags, 0)
	}
	handle, err := open(0)
	if errors.Is(err, windows.ERROR_CANT_ACCESS_FILE) {
		// An app execution alias can be started but not opened.
		handle, err = open(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	}
	if err != nil {
		return "", &os.PathError{Op: "resolve", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_PATH)
	for {
		length, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
		if err != nil {
			// Some virtual drives cannot name an open file.
			return filepath.EvalSymlinks(path)
		}
		if int(length) < len(buffer) {
			resolved := windows.UTF16ToString(buffer[:length])
			if server, ok := strings.CutPrefix(resolved, `\\?\UNC\`); ok {
				resolved = `\\` + server
			}
			// The root of a mounted volume ends in a separator.
			return filepath.Clean(strings.TrimPrefix(resolved, `\\?\`)), nil
		}
		buffer = make([]uint16, length)
	}
}

func keepDrive(path, resolved string) string {
	// A normal local path already has the spelling returned by the open
	// directory handle. Only aliases need a second walk through its parents.
	if path == resolved {
		return resolved
	}
	if named, err := filepath.EvalSymlinks(path); err == nil {
		path = named // A symbolic link can lead to a mapped drive.
	}
	drive := strings.ToUpper(filepath.VolumeName(path))
	if len(drive) != 2 || strings.HasPrefix(resolved, drive) {
		return resolved
	}
	root, err := resolve(drive + `\`)
	if err != nil {
		return resolved
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(relative) {
		return resolved
	}
	return filepath.Join(drive+`\`, relative)
}
