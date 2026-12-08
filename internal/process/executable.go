package process

import (
	"os"
	"path/filepath"
)

// LocalFile resolves a regular file whose selected and physical paths are
// both outside all synchronized folders.
func LocalFile(name string, folders []string) (string, bool) {
	resolved, ok := UnsharedPath(name, folders)
	if !ok {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return resolved, true
}

// UnsharedPath also accepts OS-managed files such as Windows app execution aliases.
func UnsharedPath(name string, folders []string) (string, bool) {
	if !filepath.IsAbs(name) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "", false
	}
	for _, folder := range folders {
		if folder == "" {
			continue
		}
		root, err := filepath.EvalSymlinks(folder)
		if err != nil {
			root = folder
		}
		for _, pair := range [][2]string{{folder, name}, {root, name}, {root, resolved}} {
			if rel, err := filepath.Rel(pair[0], pair[1]); err == nil && filepath.IsLocal(rel) {
				return "", false
			}
		}
	}
	return resolved, true
}
