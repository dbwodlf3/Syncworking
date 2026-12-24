// Package conflicts identifies Syncthing conflict copies in registered project folders.
package conflicts

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// File groups an original path and its conflict copies on this computer.
type File struct {
	Original string
	Copies   []string
	Missing  bool `json:",omitempty"` // There is no original, for example because its deletion won over an edit.
}

// Syncthing inserts the date, time and short device ID before the last extension.
var conflictCopyPattern = regexp.MustCompile(`(?s)^(.*)\.sync-conflict-[0-9]{8}-[0-9]{6}-[A-Z2-7]{7}(\.[^.]*)?$`)

// IsCopyName recognizes the Syncthing naming pattern on a base filename.
func IsCopyName(name string) bool {
	return conflictCopyPattern.MatchString(name)
}

// ReplacedBy returns the short device ID in the name of a copy. It belongs to the
// device whose version took the original path, not to the author of the copy.
func ReplacedBy(copyName string) string {
	if !IsCopyName(copyName) {
		return ""
	}
	mark := copyName[strings.LastIndex(copyName, ".sync-conflict-"):]
	return mark[len(".sync-conflict-20060102-150405-"):][:7]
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

// OriginalMissing reports whether only copies are left of a listed file.
func (files List) OriginalMissing(original string) bool {
	return slices.ContainsFunc(files, func(file File) bool { return file.Original == original && file.Missing })
}

func missing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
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
	directories          map[string]directory // By path inside the folder.
}

// directory is what a scan found in one directory.
type directory struct {
	modified time.Time
	folders  []string
	copies   []string
}

type Snapshot struct {
	Files    List
	byFolder map[string]folderScan
	nextFull time.Time
}

// ForFolder excludes old results when a registration moves or its root link is retargeted.
func (s Snapshot) ForFolder(folder projects.Folder, physical string) (List, ScanStatus) {
	scan, ok := s.byFolder[folder.ID]
	if !ok || scan.registered != folder.Path || scan.physical != physical {
		return nil, Pending
	}
	return scan.files, scan.status
}

// Fits reports whether the scan covers exactly these folders and every copy it
// found is still there, with or without its original as before.
func (s Snapshot) Fits(folders []projects.Folder) bool {
	if len(folders) != len(s.byFolder) {
		return false
	}
	for _, folder := range folders {
		if s.byFolder[folder.ID].registered != folder.Path {
			return false
		}
	}
	for _, file := range s.Files {
		for _, copyPath := range file.Copies {
			if _, err := os.Lstat(copyPath); err != nil {
				return false
			}
		}
		if missing(file.Original) != file.Missing {
			return false
		}
	}
	return true
}

func (files List) sortByOriginal() {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Original, b.Original) })
}

// Rescan returns the present state of a project. Paths stay as registered on
// this device, including linked folder roots. Reading only the directories whose
// modification time has changed since s saves most of the time. Some file
// systems, such as FAT, do not record a change. So a scan reads everything when
// a copy that it lists is gone, and also after about a hundred times as long as
// that takes, but after ten minutes at the latest. It then returns true as well.
func (s Snapshot) Rescan(folders []projects.Folder, done <-chan struct{}) (Snapshot, bool) {
	start := time.Now()
	if start.Before(s.nextFull) {
		if snapshot := s.scan(folders, done); snapshot.Fits(folders) {
			return snapshot, false
		}
	}
	snapshot := Snapshot{}.scan(folders, done)
	snapshot.nextFull = time.Now().Add(min(max(time.Minute, 100*time.Since(start)), 10*time.Minute))
	return snapshot, true
}

// scan reads the directories that have changed since s.
func (s Snapshot) scan(folders []projects.Folder, done <-chan struct{}) Snapshot {
	snapshot := Snapshot{byFolder: make(map[string]folderScan, len(folders)), nextFull: s.nextFull}
	for _, folder := range folders {
		scan := scanFolder(folder.Path, s.byFolder[folder.ID], done)
		snapshot.byFolder[folder.ID] = scan
		snapshot.Files = append(snapshot.Files, scan.files...)
	}
	if len(folders) > 1 {
		snapshot.Files.sortByOriginal()
	}
	return snapshot
}

func readDirectory(root *os.Root, physical, name string, known map[string]directory) (directory, error) {
	info, err := os.Lstat(filepath.Join(physical, filepath.FromSlash(name)))
	if err != nil {
		return directory{}, err
	}
	found := directory{modified: info.ModTime()}
	if before, ok := known[name]; ok && info.IsDir() && before.modified.Equal(found.modified) {
		return before, nil
	}
	if time.Since(found.modified) < 2*time.Second {
		found.modified = time.Time{} // The next change could leave the same time.
	}
	entries, err := fs.ReadDir(root.FS(), name)
	for _, entry := range entries {
		switch {
		case entry.IsDir():
			if ReviewablePath(entry.Name()) {
				found.folders = append(found.folders, entry.Name())
			}
		case strings.Contains(entry.Name(), ".sync-conflict-") && entry.Type().IsRegular() && IsCopyName(entry.Name()) && ReviewablePath(entry.Name()):
			found.copies = append(found.copies, entry.Name())
		}
	}
	return found, err
}

func scanFolder(root string, before folderScan, done <-chan struct{}) folderScan {
	scan := folderScan{registered: root, status: Partial}
	if !filepath.IsAbs(root) {
		return scan
	}
	physical, err := realpath.ResolveKeepingDrive(root)
	if err != nil {
		return scan
	}
	scan.physical = physical
	opened, err := os.OpenRoot(physical)
	if err != nil {
		return scan
	}
	defer opened.Close()
	if before.physical != physical {
		before.directories = nil
	}
	copiesByOriginal := make(map[string][]string)
	scan.status = Ready
	scan.directories = make(map[string]directory, len(before.directories))
	for unread := []string{"."}; len(unread) > 0; {
		select {
		case <-done:
			scan.status = Partial
			return scan
		default:
		}
		name := unread[len(unread)-1]
		unread = unread[:len(unread)-1]
		found, err := readDirectory(opened, physical, name, before.directories)
		switch {
		case name != "." && errors.Is(err, fs.ErrNotExist):
			continue // Deleted since its parent was read.
		case err != nil:
			scan.status = Partial
		default:
			scan.directories[name] = found
		}
		for _, folder := range found.folders {
			unread = append(unread, path.Join(name, folder))
		}
		for _, copyName := range found.copies {
			match := conflictCopyPattern.FindStringSubmatch(copyName)
			originalName := match[1] + match[2]
			if !ReviewablePath(originalName) {
				continue
			}
			// Show the saved local path even when the shared folder root is a symlink.
			directory := filepath.Join(root, filepath.FromSlash(name))
			original := filepath.Join(directory, originalName)
			copiesByOriginal[original] = append(copiesByOriginal[original], filepath.Join(directory, copyName))
		}
	}
	for original, copies := range copiesByOriginal {
		slices.Sort(copies)
		scan.files = append(scan.files, File{Original: original, Copies: copies, Missing: missing(original)})
	}
	scan.files.sortByOriginal()
	return scan
}
