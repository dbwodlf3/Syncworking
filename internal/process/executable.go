package process

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// LocalFile accepts a regular file that is outside every synchronized folder.
// It returns the chosen name, because a tool can depend on the name of a link:
// a Python environment, for example, is found beside it.
func LocalFile(name string, folders []string) (string, bool) {
	name, ok := UnsharedPath(name, folders)
	if !ok {
		return "", false
	}
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return name, true
}

// UnsharedPath also accepts OS-managed files such as Windows app execution aliases.
func UnsharedPath(name string, folders []string) (string, bool) {
	if _, err := realpath.Resolve(name); err != nil {
		return "", false
	}
	var roots []string
	for _, folder := range folders {
		if folder == "" {
			continue
		}
		root, err := realpath.Resolve(folder)
		if err != nil {
			root = folder
		}
		roots = append(roots, root)
	}
	name = filepath.Clean(name)
	if !outside(name, roots) {
		return "", false
	}
	return name, true
}

// outside also checks every link on the way to the file. A peer that can
// replace one of them decides what the name starts.
func outside(name string, roots []string) bool {
	parent := filepath.Dir(name)
	if parent == name {
		return true
	}
	directory, err := realpath.Resolve(parent)
	if err != nil {
		// Windows refuses to open the directory of the Store apps. An entry in
		// it that is no link still tells where it is.
		found, err := realpath.Resolve(name)
		if err != nil || !noLink(name) {
			return false
		}
		directory = filepath.Dir(found)
	}
	physical := filepath.Join(directory, filepath.Base(name))
	for _, root := range roots {
		if rel, err := filepath.Rel(root, physical); err == nil && filepath.IsLocal(rel) {
			return false
		}
	}
	if !outside(parent, roots) {
		return false
	}
	target, err := os.Readlink(physical)
	if err != nil {
		return !errors.Is(err, fs.ErrPermission) || noLink(physical)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(directory, target)
	}
	return outside(target, roots)
}

// noLink needs no permission to open the file itself.
func noLink(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0
}
