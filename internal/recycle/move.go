package recycle

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// Moved counts Recycle Bin entries, which may represent entire subtrees.
type Result struct {
	Moved       int
	BlockedPath string
	Apps        []string
	Detail      string
}

var errInUse = errors.New("다른 앱이 항목을 사용 중입니다. 작업을 저장하고 다시 시도하세요")

func mayBeLocked(err error) bool { return errors.Is(err, os.ErrPermission) || errors.Is(err, errInUse) }

// Move first gives the shell the whole folder so one Restore normally suffices.
// On Windows, even share-delete directory watchers below it can prevent that
// rename. Recycle just the occupied branches first, preserving their origins.
func Move(root, identity string) Result {
	return move(root, identity, Identity, recycleOne, pathUsers)
}

func move(root, identity string, identify func(string) (string, error), send func(string) error, users func(string) []string) Result {
	var result Result
	stop := func(path string, err error) {
		result.BlockedPath, result.Detail = path, err.Error()
		result.Apps = users(path)
		if errors.Is(err, os.ErrPermission) {
			result.Detail = "Windows가 이동을 거부했습니다. 사용 중인 앱과 폴더의 삭제 권한을 확인하세요"
		}
		slices.Sort(result.Apps)
		result.Apps = slices.Compact(result.Apps)
	}
	check := func(path string) error {
		current, err := identify(root)
		if err != nil {
			return err
		}
		if current != identity {
			return errors.New("프로젝트 폴더가 교체되었습니다. 경로를 다시 확인하세요")
		}
		// A recycle may address a link itself, but never a child reached through a link.
		parent := filepath.Dir(path)
		resolved, err := realpath.ResolveKeepingDrive(parent)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(resolved, parent); err != nil || rel != "." {
			return errors.New("연결된 경로를 통해 로컬 파일을 정리할 수 없습니다")
		}
		return nil
	}
	attempt := func(path string) error {
		if err := check(path); err != nil {
			return err
		}
		if err := send(path); err != nil {
			return err
		}
		result.Moved++
		return nil
	}
	firstErr := attempt(root)
	if firstErr == nil {
		return result
	}
	if !mayBeLocked(firstErr) {
		stop(root, firstErr)
		return result
	}
	// Collect only branches with observed open handles. An ACL failure alone
	// must not cause partial recycling of otherwise unrelated siblings.
	branches := make(map[string][]string)
	blockedPath := root
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			blockedPath = path
			return err
		}
		if path == root {
			return nil
		}
		if entry.IsDir() {
			if linked, err := linkedDirectory(path); err != nil {
				blockedPath = path
				return err
			} else if linked {
				return filepath.SkipDir
			}
		}
		if len(users(path)) == 0 {
			return nil
		}
		for child := path; child != root; child = filepath.Dir(child) {
			parent := filepath.Dir(child)
			if !slices.Contains(branches[parent], child) {
				branches[parent] = append(branches[parent], child)
			}
		}
		return nil
	})
	if err != nil {
		stop(blockedPath, err)
		return result
	}
	var retry func(string, error) bool
	retry = func(path string, failure error) bool {
		if !mayBeLocked(failure) || len(branches[path]) == 0 {
			stop(path, failure)
			return false
		}
		for _, child := range branches[path] {
			if err := attempt(child); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if !retry(child, err) {
					return false
				}
			}
		}
		if err := attempt(path); err != nil {
			stop(path, err)
			return false
		}
		return true
	}
	retry(root, firstErr)
	return result
}

// ProjectPath returns the location of a project directory directly inside a
// space. The storage root can be reached through links, but not what is below.
func ProjectPath(root, relative string) (string, error) {
	if !filepath.IsLocal(relative) || filepath.Clean(relative) != relative || strings.Count(relative, string(filepath.Separator)) != 1 {
		return "", errors.New("Syncworking 저장 위치에서 스페이스 바로 아래의 프로젝트 폴더를 선택하세요")
	}
	root, err := realpath.ResolveKeepingDrive(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, relative)
	resolved, err := realpath.ResolveKeepingDrive(path)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(resolved, path); err != nil || rel != "." {
		return "", errors.New("연결된 경로를 통해 로컬 파일을 정리할 수 없습니다")
	}
	return path, nil
}
