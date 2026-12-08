package projects

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var ErrFolderOwned = errors.New("다른 프로젝트가 사용하는 폴더 또는 그 상위·하위 폴더는 공유할 수 없습니다")

// LockFolderChanges serializes catalog ownership checks with configuring the
// sync engine and saving the entry. The operating system releases it on exit.
func (s Store) LockFolderChanges() (func(), error) {
	return s.lockFile("folder-changes.lock")
}

// An update handoff may reopen projects, which acquire the folder lock.
// Serialize handoff consumers independently of those folder operations.
func (s Store) LockUpdateHandoff() (func(), error) {
	return s.lockFile("update-handoff.lock")
}

func (s Store) lockFile(name string) (func(), error) {
	file, err := os.OpenFile(filepath.Join(s.Directory, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockFolderFile(file); err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}

func (s Store) CheckFolderOwnership(id string, folders []Folder) error {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	entries, err := s.readProjectsLocked()
	if err != nil {
		return err
	}
	return s.checkFolderOwnership(entries, id, folders)
}

// FolderOwnership lets readers with a catalog snapshot reject ambiguous
// legacy registrations without reading the catalog again for each project.
func (s Store) FolderOwnership(entries []Entry, entry Entry) error {
	if err := s.checkFolderOwnership(entries, entry.ID, entry.Project.Folders); err != nil {
		return err
	}
	if entry.StorageDirectory != "" && s.FolderRoot != "" {
		if err := s.checkFolderOwnership(entries, entry.ID, []Folder{{Path: filepath.Join(s.FolderRoot, entry.StorageDirectory)}}); err != nil {
			return err
		}
	}
	for _, binding := range entry.GitFolders {
		if err := s.checkFolderOwnership(entries, entry.ID, []Folder{{Path: binding.Path}}); err != nil {
			return err
		}
	}
	return nil
}

// ResolveFolderPath resolves the nearest existing ancestor so directory aliases
// also work for offline shares and planned folders that do not yet exist.
func ResolveFolderPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("공유 폴더에는 절대 경로가 필요합니다")
	}
	path = filepath.Clean(path)
	for parent := path; ; parent = filepath.Dir(parent) {
		resolved, err := filepath.EvalSymlinks(parent)
		if err == nil {
			tail, err := filepath.Rel(parent, path)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, tail), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if parent == filepath.Dir(parent) {
			return path, nil
		}
	}
}

// ContainsPath compares path components and includes the parent itself.
// Callers resolve symlinks first when comparing physical locations.
func ContainsPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func FoldersOverlap(a, b string) bool {
	return ContainsPath(a, b) || ContainsPath(b, a)
}

func (s Store) checkFolderOwnership(entries []Entry, id string, folders []Folder) error {
	var paths []string
	for _, f := range folders {
		if f.Path == "" {
			continue
		}
		path, err := ResolveFolderPath(f.Path)
		if err != nil {
			return err
		}
		for _, other := range paths {
			if FoldersOverlap(path, other) {
				return errors.New("서로 겹치는 폴더는 한 프로젝트에 넣을 수 없습니다")
			}
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return nil
	}
	check := func(path string) error {
		root, err := ResolveFolderPath(path)
		if err != nil {
			return err
		}
		for _, candidate := range paths {
			if FoldersOverlap(root, candidate) {
				return ErrFolderOwned
			}
		}
		return nil
	}
	for _, other := range entries {
		if other.ID == id {
			continue
		}
		if other.StorageDirectory != "" && s.FolderRoot != "" {
			if err := check(filepath.Join(s.FolderRoot, other.StorageDirectory)); err != nil {
				return err
			}
		}
		for _, f := range other.Project.Folders {
			if f.Path != "" {
				if err := check(f.Path); err != nil {
					return err
				}
			}
		}
		for _, binding := range other.GitFolders {
			if binding.Path != "" {
				if err := check(binding.Path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// SharedPaths returns the local data folders from registered projects.
func SharedPaths(entries []Entry) []string {
	var paths []string
	for _, entry := range entries {
		for _, folder := range entry.Project.Folders {
			if folder.Path != "" {
				paths = append(paths, folder.Path)
			}
		}
	}
	return paths
}
