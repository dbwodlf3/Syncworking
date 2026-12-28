package conflicts

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// Changes collects parent directories, not individual saves. A nil set for a
// folder asks for a fresh inventory after too many distinct directories.
type Changes map[string]map[string]bool

const maxChangedDirectories = 256

func (c *Changes) Note(folder, name string) {
	if !strings.Contains(name, ".sync-conflict-") {
		return
	}
	name = filepath.ToSlash(name)
	if len(name) > 8192 || !fs.ValidPath(name) || !IsCopyName(path.Base(name)) || !ReviewablePath(name) {
		return
	}
	c.addDirectory(folder, path.Dir(name))
}

func (c *Changes) addDirectory(folder, dir string) {
	if *c == nil {
		*c = make(Changes)
	}
	dirs, known := (*c)[folder]
	if !known {
		dirs = make(map[string]bool)
		(*c)[folder] = dirs
	}
	if dirs != nil {
		dirs[dir] = true
		if len(dirs) > maxChangedDirectories {
			(*c)[folder] = nil
		}
	}
}

// Refresh consumes a batch of hints and checks known copies. A local rename
// or removal can precede its notification. Read just that directory too.
// A new or moved folder gets its own inventory. Other folders keep theirs.
func (s Snapshot) Refresh(folders []projects.Folder, changes Changes, done <-chan struct{}) (Snapshot, bool) {
	if s.byFolder == nil {
		return Snapshot{}, false
	}
	for _, folder := range folders {
		before, ok := s.byFolder[folder.ID]
		// A drive can return, or a link at the registered root can be
		// retargeted, without an event from the old physical directory.
		physical, _ := realpath.ResolveKeepingDrive(folder.Path)
		if !ok || before.registered != folder.Path || physical != before.physical {
			if changes == nil {
				changes = make(Changes)
			}
			changes[folder.ID] = nil
			continue
		}
		for _, file := range before.files {
			if !file.current() {
				dir, err := filepath.Rel(folder.Path, filepath.Dir(file.Original))
				if err != nil {
					return Snapshot{}, false
				}
				changes.addDirectory(folder.ID, filepath.ToSlash(dir))
			}
		}
	}
	if len(changes) == 0 && len(folders) == len(s.byFolder) {
		return s, true
	}
	next := Snapshot{byFolder: make(map[string]folderScan, len(folders))}
	for _, folder := range folders {
		dirs, changed := changes[folder.ID]
		if !changed {
			next.byFolder[folder.ID] = s.byFolder[folder.ID]
			continue
		}
		before := s.byFolder[folder.ID]
		scan, ok := before.refresh(dirs, done)
		if !ok {
			scan = scanFolder(folder.Path, before, done)
		}
		next.byFolder[folder.ID] = scan
	}
	next.collectFiles()
	return next, true
}

func (scan folderScan) refresh(dirs map[string]bool, done <-chan struct{}) (folderScan, bool) {
	if dirs == nil || scan.status != Ready {
		return folderScan{}, false
	}
	root, err := os.OpenRoot(scan.physical)
	if err != nil {
		return folderScan{}, false
	}
	defer root.Close()
	skip, _ := directoryExclusions(root)
	copies := make(map[string][]string)
directories:
	for dir := range dirs {
		select {
		case <-done:
			return folderScan{}, false
		default:
		}
		// A notification can name a child deep in a now excluded tree.
		// Check the whole path before even looking up that child on disk.
		for parent := dir; parent != "."; parent = path.Dir(parent) {
			if skip(parent) {
				continue directories
			}
		}
		// As in the initial walk, do not descend through directory links.
		for parent := dir; parent != "."; parent = path.Dir(parent) {
			info, err := root.Lstat(filepath.FromSlash(parent))
			if errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir() {
				continue directories // Removed or replaced since the notification.
			}
			if err != nil {
				return folderScan{}, false
			}
		}
		list, err := readDirectory(root, dir, false, done)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return folderScan{}, false
		}
		scan.stats.TargetedDirectories++
		scan.stats.TargetedEntries += list.entries
		collectCopies(copies, filepath.Join(scan.registered, filepath.FromSlash(dir)), list.copies)
	}
	files := fileList(copies)
	for _, file := range scan.files {
		relative, err := filepath.Rel(scan.registered, filepath.Dir(file.Original))
		if err != nil {
			return folderScan{}, false
		}
		if !dirs[filepath.ToSlash(relative)] {
			files = append(files, file)
		}
	}
	files.sortByOriginal()
	scan.files = files
	return scan, true
}
