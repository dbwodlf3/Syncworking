// Package conflicts identifies Syncthing conflict copies in registered project folders.
package conflicts

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// File groups an original path and its conflict copies on this computer.
type File struct {
	Original string
	Copies   []string
}

// Syncthing inserts the date, time and short device ID before the last extension.
var conflictCopyPattern = regexp.MustCompile(`(?s)^(.*)\.sync-conflict-[0-9]{8}-[0-9]{6}-[A-Z2-7]{7}(\.[^.]*)?$`)

// IsCopyName recognizes the Syncthing naming pattern on a base filename.
func IsCopyName(name string) bool {
	return conflictCopyPattern.MatchString(name)
}

// ReviewablePath also applies to a cached conflict whose directory has changed.
func ReviewablePath(relative string) bool {
	if !filepath.IsLocal(relative) || relative == "." {
		return false
	}
	for part := range strings.SplitSeq(filepath.ToSlash(relative), "/") {
		if part == "." || part == ".." || strings.EqualFold(part, ".godot") || projects.IsPrivateName(part) {
			return false
		}
	}
	return true
}

// List is a snapshot of the originals and copies found in one project.
type List []File

func (files List) ContainsPath(path string) bool {
	return slices.ContainsFunc(files, func(file File) bool {
		return file.Original == path || slices.Contains(file.Copies, path)
	})
}

// ContainsPair requires a copy that was found alongside this particular original.
func (files List) ContainsPair(original, copyPath string) bool {
	return slices.ContainsFunc(files, func(file File) bool {
		return file.Original == original && slices.Contains(file.Copies, copyPath)
	})
}

type ScanStatus string

const (
	Pending ScanStatus = "pending"
	Partial ScanStatus = "partial"
	Ready   ScanStatus = "ready"
)

type folderScan struct {
	registered, physical string
	files                List
	status               ScanStatus
}

type Snapshot struct {
	Files    List
	byFolder map[string]folderScan
}

// ForFolder excludes old results when a registration moves or its root link is retargeted.
func (s Snapshot) ForFolder(folder projects.Folder, physical string) (List, ScanStatus) {
	scan, ok := s.byFolder[folder.ID]
	if !ok || scan.registered != folder.Path || scan.physical != physical {
		return nil, Pending
	}
	return scan.files, scan.status
}

func (files List) sortByOriginal() {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Original, b.Original) })
}

// Scan keeps paths as registered on this device, including linked folder roots.
func Scan(folders []projects.Folder, done <-chan struct{}) Snapshot {
	snapshot := Snapshot{byFolder: make(map[string]folderScan, len(folders))}
	for _, folder := range folders {
		scan := scanFolder(folder.Path, done)
		snapshot.byFolder[folder.ID] = scan
		snapshot.Files = append(snapshot.Files, scan.files...)
	}
	if len(folders) > 1 {
		snapshot.Files.sortByOriginal()
	}
	return snapshot
}

func scanFolder(root string, done <-chan struct{}) folderScan {
	scan := folderScan{registered: root, status: Partial}
	if !filepath.IsAbs(root) {
		return scan
	}
	physical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return scan
	}
	scan.physical = physical
	directory, err := os.OpenRoot(physical)
	if err != nil {
		return scan
	}
	defer directory.Close()
	copiesByOriginal := make(map[string][]string)
	scan.status = Ready
	err = fs.WalkDir(directory.FS(), ".", func(current string, entry fs.DirEntry, err error) error {
		select {
		case <-done:
			scan.status = Partial
			return fs.SkipAll
		default:
		}
		if err != nil {
			scan.status = Partial
			return nil
		}
		if entry.IsDir() {
			if current != "." && !ReviewablePath(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.Contains(entry.Name(), ".sync-conflict-") || !entry.Type().IsRegular() {
			return nil
		}
		match := conflictCopyPattern.FindStringSubmatch(entry.Name())
		if match == nil {
			return nil
		}
		originalName := match[1] + match[2]
		if !ReviewablePath(originalName) || !ReviewablePath(entry.Name()) {
			return nil
		}
		// Show the saved local path even when the shared folder root is a symlink.
		copyPath := filepath.Join(root, filepath.FromSlash(current))
		original := filepath.Join(filepath.Dir(copyPath), originalName)
		copiesByOriginal[original] = append(copiesByOriginal[original], copyPath)
		return nil
	})
	if err != nil {
		scan.status = Partial
	}
	for original, copies := range copiesByOriginal {
		slices.Sort(copies)
		scan.files = append(scan.files, File{Original: original, Copies: copies})
	}
	scan.files.sortByOriginal()
	return scan
}
