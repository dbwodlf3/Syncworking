// Package conflicts identifies Syncthing conflict copies in registered project folders.
package conflicts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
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
var conflictCopyPattern = regexp.MustCompile(`(?s)^(.*)\.sync-conflict-[0-9]{8}-[0-9]{6}-([A-Z2-7]{7})(\.[^.]*)?$`)

// IsCopyName recognizes the Syncthing naming pattern on a base filename.
func IsCopyName(name string) bool {
	return conflictCopyPattern.MatchString(name)
}

// ReplacedBy returns the short device ID in the name of a copy. It belongs to the
// device whose version took the original path, not to the author of the copy.
func ReplacedBy(copyName string) string {
	match := conflictCopyPattern.FindStringSubmatch(copyName)
	if match == nil {
		return ""
	}
	return match[2]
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
	stats                ScanStats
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

func (file File) current() bool {
	for _, copyPath := range file.Copies {
		if info, err := os.Lstat(copyPath); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return missing(file.Original) == file.Missing
}

func (files List) sortByOriginal() {
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Original, b.Original) })
}

// Scan inventories a new set of registered folders.
func Scan(folders []projects.Folder, done <-chan struct{}) Snapshot {
	return Snapshot{}.Rescan(folders, done)
}

// Rescan retains a baseline for registrations that still point to the same
// directory. Refresh handles notifications in between safety scans.
func (s Snapshot) Rescan(folders []projects.Folder, done <-chan struct{}) Snapshot {
	snapshot := Snapshot{byFolder: make(map[string]folderScan, len(folders))}
	for _, folder := range folders {
		snapshot.byFolder[folder.ID] = scanFolder(folder.Path, s.byFolder[folder.ID], done)
	}
	snapshot.collectFiles()
	return snapshot
}

func (s *Snapshot) collectFiles() {
	for _, scan := range s.byFolder {
		s.Files = append(s.Files, scan.files...)
	}
	if len(s.byFolder) > 1 {
		s.Files.sortByOriginal()
	}
}

func reviewableCopy(entry fs.DirEntry) bool {
	return strings.Contains(entry.Name(), ".sync-conflict-") && entry.Type().IsRegular() &&
		IsCopyName(entry.Name()) && ReviewablePath(entry.Name())
}

type directoryContents struct {
	folders, copies  []string
	entries, skipped int
}

// Read names in bounded chunks. A targeted refresh never descends into
// another directory. Counting the entries requires no per-file stat calls.
func readDirectory(root *os.Root, name string, descend bool, done <-chan struct{}) (list directoryContents, err error) {
	dir, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return list, err
	}
	defer dir.Close()
	for {
		select {
		case <-done:
			return list, context.Canceled
		default:
		}
		entries, err := dir.ReadDir(256)
		list.entries += len(entries)
		for _, entry := range entries {
			if entry.IsDir() {
				if !descend {
					continue
				}
				if ReviewablePath(entry.Name()) {
					list.folders = append(list.folders, entry.Name())
				} else {
					list.skipped++
				}
			} else if reviewableCopy(entry) {
				list.copies = append(list.copies, entry.Name())
			}
		}
		if err == io.EOF {
			return list, nil
		}
		if err != nil {
			return list, err
		}
	}
}

// A missing or unreadable rule file must not hide a potential conflict.
// Read the local file only. Includes and exceptions limit pruning.
func directoryExclusions(root *os.Root) (func(string) bool, string) {
	data, _, err := atomicfile.ReadRegularAt(root, ".stignore", 4<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return func(string) bool { return false }, "missing"
	}
	if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return func(string) bool { return false }, "unreadable"
	}
	return projects.ScanExclusions(strings.Split(string(data), "\n")), "loaded"
}

func scanFolder(root string, previous folderScan, done <-chan struct{}) (scan folderScan) {
	start := time.Now()
	scan = folderScan{registered: root, status: Partial}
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
	scan.stats.begin(previous, root, physical)
	var tree ScanTree
	defer func() {
		scan.stats.keep(tree)
		sample := &scan.stats.Latest
		sample.Status = scan.status
		sample.ElapsedMS = time.Since(start).Milliseconds()
		sample.FinishedAt = time.Now().UTC()
	}()
	skip, rules := directoryExclusions(opened)
	scan.stats.Latest.Rules = rules
	copiesByOriginal := make(map[string][]string)
	scan.status = Ready
	for unread := []string{"."}; len(unread) > 0; {
		select {
		case <-done:
			scan.status = Partial
			return scan
		default:
		}
		name := unread[len(unread)-1]
		unread = unread[:len(unread)-1]
		list, err := readDirectory(opened, name, true, done)
		switch {
		case name != "." && errors.Is(err, fs.ErrNotExist):
			continue // Deleted since its parent was read.
		case errors.Is(err, context.Canceled):
			scan.status = Partial
			return scan
		case err != nil:
			scan.status = Partial
		}
		scan.stats.record(&tree, name, list.entries)
		scan.stats.Latest.Skipped += list.skipped
		for _, folder := range list.folders {
			child := path.Join(name, folder)
			if skip(child) {
				scan.stats.Latest.Skipped++
				scan.stats.Latest.ByRule++
				continue
			}
			unread = append(unread, child)
		}
		if len(list.copies) > 0 {
			collectCopies(copiesByOriginal, filepath.Join(root, filepath.FromSlash(name)), list.copies)
		}
	}
	scan.files = fileList(copiesByOriginal)
	return scan
}

// Keep the registered spelling even when the shared folder root is a symlink.
func collectCopies(copiesByOriginal map[string][]string, directory string, names []string) {
	for _, copyName := range names {
		match := conflictCopyPattern.FindStringSubmatch(copyName)
		originalName := match[1] + match[3]
		if !ReviewablePath(originalName) {
			continue
		}
		original := filepath.Join(directory, originalName)
		copiesByOriginal[original] = append(copiesByOriginal[original], filepath.Join(directory, copyName))
	}
}

func fileList(copiesByOriginal map[string][]string) List {
	var files List
	for original, copies := range copiesByOriginal {
		slices.Sort(copies)
		files = append(files, File{Original: original, Copies: copies, Missing: missing(original)})
	}
	files.sortByOriginal()
	return files
}
