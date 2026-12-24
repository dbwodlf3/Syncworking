package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"github.com/dbwodlf3/Syncworking/internal/recycle"
)

// LocalCopy is confirmed by the desktop user. The identity is checked again
// after disconnecting and on retry, even if a new folder has the same name.
type LocalCopy struct{ Path, Identity string }

var errCopyChanged = errors.New("로컬 폴더가 변경되었습니다. 폴더를 다시 선택하세요")
var errCopyActive = errors.New("이 폴더를 사용하는 Syncworking 프로젝트의 연결을 먼저 해제하세요")
var errOtherInstance = errors.New("다른 Syncworking 창에서 이 프로젝트의 동기화를 먼저 중지하세요")

func (d *Desktop) copyAt(relative string) (LocalCopy, error) {
	path, err := recycle.ProjectPath(d.joinRoot, relative)
	if err != nil {
		return LocalCopy{}, err
	}
	identity, err := recycle.Identity(path)
	if err != nil {
		return LocalCopy{}, err
	}
	return LocalCopy{Path: path, Identity: identity}, nil
}

func (d *Desktop) ProjectLocalCopy(id string) (LocalCopy, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return LocalCopy{}, err
	}
	if !recycle.Supported || entry.StorageDirectory == "" {
		return LocalCopy{}, nil
	}
	// A missing or inaccessible copy still permits disconnecting the project.
	copy, _ := d.copyAt(entry.StorageDirectory)
	return copy, nil
}

func (d *Desktop) copyReceipt(path string) string {
	return filepath.Join(d.library, fmt.Sprintf("local-copy-%x.json", sha256.Sum256([]byte(strings.ToLower(filepath.Clean(path))))))
}

func (d *Desktop) checkCopyProfiles(path string, needHistory bool) (bool, error) {
	dirs, err := os.ReadDir(d.root)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	physical, err := realpath.Resolve(path)
	if err != nil {
		return false, err
	}
	known := make(map[string]bool)
	for _, dir := range dirs {
		if !dir.IsDir() || len(dir.Name()) != sha256.Size*2 {
			continue
		}
		profile := filepath.Join(d.root, dir.Name())
		active, err := recycle.ProfileInUse(profile)
		if err != nil {
			return false, err
		}
		if !active && !needHistory {
			continue
		}
		config, err := readProfileConfig(profile)
		if err != nil {
			if active {
				return false, err
			}
			continue
		}
		for _, f := range config.Folders {
			if !filepath.IsAbs(f.Path) {
				if active {
					return false, errCopyActive
				}
				continue
			}
			location := filepath.Clean(f.Path)
			if active {
				used, err := projects.ResolveFolderPath(location)
				if err != nil {
					return false, err
				}
				if projects.FoldersOverlap(physical, used) {
					return false, errCopyActive
				}
			}
			projectID, _, _ := strings.Cut(f.ID, "-")
			if needHistory && projects.ValidID(projectID) && projects.ValidFolderID(projectID, f.ID) && strings.EqualFold(filepath.Dir(location), path) {
				known[strings.ToLower(filepath.Base(location))] = true
			}
		}
	}
	if len(known) == 0 {
		return false, nil
	}
	// Older releases had no disconnect receipt. Only offer a project container
	// if its remaining top-level entries are all recorded shared directories.
	entries, err := os.ReadDir(path)
	if err != nil {
		return false, err
	}
	for _, item := range entries {
		if !item.IsDir() || !known[strings.ToLower(item.Name())] {
			return false, nil
		}
	}
	return true, nil
}

func (d *Desktop) previewDetachedCopy(path string) (LocalCopy, error) {
	if !recycle.Supported || !filepath.IsAbs(path) {
		return LocalCopy{}, errors.New("프로젝트 저장 폴더를 선택하세요")
	}
	// A person can choose the folder through a linked home directory. The copy
	// that was offered already has the resolved path.
	relative, err := filepath.Rel(d.joinRoot, path)
	if err != nil || !filepath.IsLocal(relative) {
		root, err := realpath.ResolveKeepingDrive(d.joinRoot)
		if err != nil {
			return LocalCopy{}, err
		}
		if relative, err = filepath.Rel(root, path); err != nil {
			return LocalCopy{}, err
		}
	}
	copy, err := d.copyAt(relative)
	if err != nil {
		return LocalCopy{}, err
	}
	if err = d.registry().CheckFolderOwnership("", []projects.Folder{{Path: copy.Path}}); err != nil {
		if errors.Is(err, projects.ErrFolderOwned) {
			return LocalCopy{}, errCopyActive
		}
		return LocalCopy{}, err
	}
	data, err := os.ReadFile(d.copyReceipt(copy.Path))
	legacy := errors.Is(err, os.ErrNotExist)
	if !legacy {
		if err != nil {
			return LocalCopy{}, err
		}
		var saved LocalCopy
		if err = json.Unmarshal(data, &saved); err != nil {
			return LocalCopy{}, err
		}
		if !strings.EqualFold(saved.Path, copy.Path) || saved.Identity != copy.Identity {
			return LocalCopy{}, errCopyChanged
		}
	}
	known, err := d.checkCopyProfiles(copy.Path, legacy)
	if err != nil {
		return LocalCopy{}, err
	}
	if legacy && !known {
		return LocalCopy{}, errors.New("이 폴더를 해제된 프로젝트의 로컬 복사본으로 확인할 수 없습니다")
	}
	return copy, nil
}

func (d *Desktop) RecycleLocalCopy(confirmed LocalCopy) (recycle.Result, error) {
	// Client settings leave the folder first. Their setup can hold it open.
	if monitor := d.connections(); monitor != nil {
		monitor.scan(context.Background(), time.Now())
	}
	store := d.registry()
	release, err := store.LockFolderChanges()
	if err != nil {
		return recycle.Result{}, err
	}
	defer release()
	copy, err := d.previewDetachedCopy(confirmed.Path)
	if err != nil {
		return recycle.Result{}, err
	}
	if confirmed.Identity != copy.Identity {
		return recycle.Result{}, errCopyChanged
	}
	// Keep evidence for a retry even if some of the legacy marker folders
	// have already moved. This file is local and outside the sync tree.
	receipt := d.copyReceipt(copy.Path)
	if err = atomicfile.WriteJSON(receipt, copy); err != nil {
		return recycle.Result{}, err
	}
	result := recycle.Move(copy.Path, copy.Identity)
	if result.BlockedPath == "" {
		if _, err = os.Lstat(copy.Path); !os.IsNotExist(err) {
			result.BlockedPath, result.Detail = copy.Path, errCopyChanged.Error()
			if err != nil {
				result.Detail = err.Error()
			}
			return result, nil
		}
		if err = os.Remove(receipt); err != nil && !os.IsNotExist(err) {
			log.Printf("remove local copy receipt: %v", err)
		}
	}
	return result, nil
}
