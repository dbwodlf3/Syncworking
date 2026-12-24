// Package realpath finds where a file or directory is physically stored.
// Links, junctions, mounted volumes, substituted and mapped drives give one
// place several names, so only resolved paths can be compared.
package realpath

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
)

// Resolve returns the physical path of an existing file or directory.
func Resolve(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("an absolute path is required")
	}
	return resolve(path)
}

// ResolveKeepingDrive returns the path to store or to give to another program.
// It differs from Resolve on a mapped or substituted drive, which keeps its
// letter. Only that letter brings the credentials for a server and reconnects
// it, and other programs know the folder by it.
func ResolveKeepingDrive(path string) (string, error) {
	resolved, err := Resolve(path)
	if err != nil {
		return "", err
	}
	return keepDrive(path, resolved), nil
}

// OnDrive reports whether an absolute path is on a drive of this PC. Windows signs
// the user in to any other server that a path names, so do not look there for one
// that came from someone else.
func OnDrive(path string) bool {
	volume := strings.TrimPrefix(filepath.ToSlash(filepath.VolumeName(path)), "//?/")
	return runtime.GOOS != "windows" || len(volume) == 2 && volume[1] == ':'
}

// Same reports whether both names now lead to the same place.
func Same(a, b string) bool {
	first, err := Resolve(a)
	if err != nil {
		return false
	}
	second, err := Resolve(b)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(first, second)
	return err == nil && relative == "."
}
