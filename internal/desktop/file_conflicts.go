package desktop

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type FileConflict struct {
	Original string
	Copies   []string
}

// Syncthing inserts the date, time and short device ID before the last extension.
var conflictCopyPattern = regexp.MustCompile(`(?s)^(.*)\.sync-conflict-[0-9]{8}-[0-9]{6}-[A-Z2-7]{7}(\.[^.]*)?$`)

func (d *Desktop) monitorFileConflicts() {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-d.done:
			return
		case <-timer.C:
			d.scanFileConflicts()
			timer.Reset(4 * time.Second)
		}
	}
}

func (d *Desktop) scanFileConflicts() {
	entries, err := d.registry().Projects()
	if err != nil {
		return
	}
	snapshot := make(map[string][]FileConflict)
	for _, entry := range entries {
		if err := d.registry().FolderOwnership(entries, entry); err != nil {
			continue
		}
		conflicts := make(map[string][]string)
		for _, folder := range entry.Project.Folders {
			scanConflictFolder(folder.Path, d.done, conflicts)
		}
		for original, copies := range conflicts {
			slices.Sort(copies)
			snapshot[entry.ID] = append(snapshot[entry.ID], FileConflict{Original: original, Copies: copies})
		}
		slices.SortFunc(snapshot[entry.ID], func(a, b FileConflict) int {
			return strings.Compare(a.Original, b.Original)
		})
	}
	d.mu.Lock()
	d.fileConflicts = snapshot
	d.mu.Unlock()
}

func scanConflictFolder(root string, done <-chan struct{}, conflicts map[string][]string) {
	if !filepath.IsAbs(root) {
		return
	}
	path, err := filepath.EvalSymlinks(root)
	if err != nil {
		return
	}
	_ = filepath.WalkDir(path, func(current string, entry fs.DirEntry, err error) error {
		select {
		case <-done:
			return fs.SkipAll
		default:
		}
		if err != nil {
			// Unavailable folders do not prevent checking the rest of the project.
			return nil
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".godot", ".stfolder", ".stversions":
				if current != path {
					return fs.SkipDir
				}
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
		if originalName == "" || originalName == "." || originalName == ".." {
			return nil
		}
		// Show the saved local path even when the shared folder root is a symlink.
		relative, err := filepath.Rel(path, current)
		if err != nil {
			return nil
		}
		copyPath := filepath.Join(root, relative)
		original := filepath.Join(filepath.Dir(copyPath), originalName)
		conflicts[original] = append(conflicts[original], copyPath)
		return nil
	})
}
