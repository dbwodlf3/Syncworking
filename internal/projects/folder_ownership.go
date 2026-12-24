package projects

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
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
	catalog, err := s.readProjectsLocked()
	if err != nil {
		return err
	}
	return s.checkFolderOwnership(catalog, id, folders)
}

// FolderOwnership lets readers with a catalog snapshot reject ambiguous
// legacy registrations without reading the catalog again for each project.
func (s Store) FolderOwnership(catalog Catalog, entry Entry) error {
	if err := s.checkFolderOwnership(catalog, entry.ID, entry.Project.Folders); err != nil {
		return err
	}
	for _, path := range s.privatePaths(entry) {
		if err := s.checkFolderOwnership(catalog, entry.ID, []Folder{{Path: path}}); err != nil {
			return err
		}
	}
	return nil
}

// privatePaths lists the directories that a project uses besides its folders.
func (s Store) privatePaths(entry Entry) []string {
	var paths []string
	if entry.StorageDirectory != "" && s.FolderRoot != "" {
		paths = append(paths, filepath.Join(s.FolderRoot, entry.StorageDirectory))
	}
	for _, binding := range entry.GitFolders {
		if binding.Path != "" {
			paths = append(paths, binding.Path)
		}
	}
	return paths
}

// ResolvingOnce returns a store for one pass over the catalog. It looks up the
// physical path of each folder once, although every project is compared with
// every other. It is not safe for concurrent use.
func (s Store) ResolvingOnce() Store {
	s.resolved = map[string]string{}
	return s
}

func (s Store) resolveFolderPath(path string) (string, error) {
	if resolved, ok := s.resolved[path]; ok {
		return resolved, nil
	}
	resolved, err := ResolveFolderPath(path)
	if err == nil && s.resolved != nil {
		s.resolved[path] = resolved
	}
	return resolved, err
}

// ResolveFolderPath resolves the nearest ancestor that can be opened, so
// directory aliases also work for offline shares, for folders without access
// and for planned folders that do not yet exist.
func ResolveFolderPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("공유 폴더에는 절대 경로가 필요합니다")
	}
	path = filepath.Clean(path)
	for parent := path; ; parent = filepath.Dir(parent) {
		if resolved, err := realpath.Resolve(parent); err == nil {
			tail, err := filepath.Rel(parent, path)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, tail), nil
		}
		if parent == filepath.Dir(parent) {
			return path, nil
		}
	}
}

// ContainsPath compares path components and includes the parent itself.
// Callers resolve both paths first when comparing physical locations.
func ContainsPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func FoldersOverlap(a, b string) bool {
	return ContainsPath(a, b) || ContainsPath(b, a)
}

func (s Store) checkFolderOwnership(catalog Catalog, id string, folders []Folder) error {
	var paths []string
	for _, f := range folders {
		if f.Path == "" {
			continue
		}
		path, err := s.resolveFolderPath(f.Path)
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
	check := func(owner string, owned []string) error {
		for _, path := range owned {
			root, err := s.resolveFolderPath(path)
			if err != nil {
				return err
			}
			for _, candidate := range paths {
				if FoldersOverlap(root, candidate) {
					return fmt.Errorf("%w: %s", ErrFolderOwned, owner)
				}
			}
		}
		return nil
	}
	var current []string
	for _, other := range catalog.Projects {
		owned := append(other.Project.paths(), s.privatePaths(other)...)
		if other.ID == id {
			current = owned
		} else if err := check(other.Label(), owned); err != nil {
			return err
		}
	}
	for _, other := range catalog.Unreadable {
		if other.ID == id {
			continue
		}
		if other.located {
			if err := check(other.File, other.folders); err != nil {
				return err
			}
			continue
		}
		// The project can own any other folder. Those already in use were
		// checked earlier, and storage creates a new directory for a project.
		for _, folder := range folders {
			if folder.Path != "" && !slices.Contains(current, folder.Path) && (id == "" || !ContainsPath(s.FolderRoot, folder.Path)) {
				return fmt.Errorf("프로젝트 정보를 읽을 수 없어 폴더가 겹치는지 확인할 수 없습니다. 파일을 복구하거나 그 프로젝트의 연결을 해제하세요: %s", other.File)
			}
		}
	}
	return nil
}

func (p Project) paths() []string {
	var paths []string
	for _, folder := range p.Folders {
		if folder.Path != "" {
			paths = append(paths, folder.Path)
		}
	}
	return paths
}

// SharedPaths returns the local folders that peers can write to.
func (c Catalog) SharedPaths() []string {
	var paths []string
	for _, entry := range c.Projects {
		paths = append(paths, entry.Project.paths()...)
	}
	for _, project := range c.Unreadable {
		paths = append(paths, project.folders...)
	}
	return paths
}
