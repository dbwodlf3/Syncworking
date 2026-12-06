package projects

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// New files may not exist yet. Resolve their nearest existing ancestor within
// the opened root, rejecting dangling links and paths through regular files.
func ValidPlannedPath(root *os.Root, path string) bool {
	for part := path; ; part = filepath.Dir(part) {
		info, err := root.Stat(part)
		if err == nil {
			return part == path || info.IsDir()
		}
		if !errors.Is(err, fs.ErrNotExist) || part == "." {
			return false
		}
		if _, err := root.Lstat(part); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
}
