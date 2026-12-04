package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

var changeIDPattern = regexp.MustCompile("^[a-f0-9]{24}$")

// Each change has its own synced file so edits made on disconnected peers can
// be combined when they meet. Folder IDs are never reused after removal.
type projectChange struct {
	Folder   *projects.Folder `json:",omitempty"`
	RemoveID string           `json:",omitempty"`
	Name     string           `json:",omitempty"`
	Revision uint64           `json:",omitempty"`
}

func (session *syncSession) writeProjectManifest(project projects.Project) error {
	project = project.ForSharing()
	baseline := filepath.Join(session.manifestDir, "baseline.json")
	if _, err := os.Stat(baseline); os.IsNotExist(err) {
		if err := writeProjectMetadata(baseline, project); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return writeProjectMetadata(filepath.Join(session.manifestDir, "project.json"), project)
}

func (engine *syncEngine) publishChange(id string, change projectChange) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return errors.New("먼저 프로젝트를 여세요")
	}
	return engine.active.publishChange(id, change)
}

func (session *syncSession) publishChange(id string, change projectChange) error {
	return writeProjectMetadata(session.changePath(id), change)
}

func (session *syncSession) changePath(id string) string {
	return filepath.Join(session.manifestDir, "change-"+id+".json")
}

func (engine *syncEngine) publishRename(entry projects.Entry) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil {
		return errors.New("먼저 프로젝트를 여세요")
	}
	pending := entry.PendingRename
	if !changeIDPattern.MatchString(pending.ID) || !projects.ValidLabel(pending.Name) {
		return errors.New("저장된 프로젝트 이름 변경을 읽을 수 없습니다")
	}
	var existing projectChange
	found, err := readProjectMetadata(session.changePath(pending.ID), &existing)
	if found || err != nil {
		return err
	}
	_, revision, err := session.mergeProject(entry.Project)
	if err != nil {
		return err
	}
	return session.publishChange(pending.ID, projectChange{Name: pending.Name, Revision: revision + 1})
}

func (engine *syncEngine) mergedProject(current projects.Project) (projects.Project, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return current.ForSharing(), nil
	}
	merged, _, err := engine.active.mergeProject(current)
	return merged, err
}

func (session *syncSession) mergeProject(current projects.Project) (projects.Project, uint64, error) {
	var base projects.Project
	found, err := readProjectMetadata(filepath.Join(session.manifestDir, "baseline.json"), &base)
	if err == nil && !found && session.role == "guest" {
		found, err = readProjectMetadata(filepath.Join(session.manifestDir, "project.json"), &base)
	}
	if err != nil {
		return projects.Project{}, 0, err
	}
	if !found {
		base = current.ForSharing()
	}
	if base.ID != current.ID || base.Name != current.Name {
		return projects.Project{}, 0, errors.New("동기화된 프로젝트 정보가 일치하지 않습니다")
	}
	if err := base.Validate(); err != nil {
		return projects.Project{}, 0, err
	}
	base = base.ForSharing()
	files, err := os.ReadDir(session.manifestDir)
	if err != nil {
		return projects.Project{}, 0, err
	}
	folders := base.Folders
	removed := make(map[string]bool)
	var revision uint64
	// os.ReadDir orders filenames, which settles ties between offline renames.
	for _, file := range files {
		name, hasPrefix := strings.CutPrefix(file.Name(), "change-")
		id, hasSuffix := strings.CutSuffix(name, ".json")
		if !hasPrefix || !hasSuffix || !changeIDPattern.MatchString(id) || !file.Type().IsRegular() {
			continue
		}
		var change projectChange
		present, err := readProjectMetadata(session.changePath(id), &change)
		if err != nil {
			return projects.Project{}, 0, err
		}
		if !present {
			continue
		}
		switch {
		case change.Folder != nil && projects.ValidLabel(change.Folder.Name) &&
			change.Folder.ID == base.ID+"-"+id:
			folders = append(folders, projects.Folder{ID: change.Folder.ID, Name: change.Folder.Name})
		case change.RemoveID != "":
			removed[change.RemoveID] = true
		case change.Revision > 0 && change.Revision < ^uint64(0) &&
			change.Revision >= revision && projects.ValidLabel(change.Name):
			revision = change.Revision
			base.DisplayName = change.Name
			if change.Name == base.Name {
				base.DisplayName = ""
			}
		}
	}
	base.Folders = nil
	seen := make(map[string]bool)
	for _, folder := range folders {
		if removed[folder.ID] || seen[folder.ID] {
			continue
		}
		seen[folder.ID] = true
		base.Folders = append(base.Folders, folder)
		if len(base.Folders) == projects.MaxFolders {
			break
		}
	}
	return base, revision, nil
}

func writeProjectMetadata(target string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(target); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
		if old, err := os.ReadFile(target); err == nil && bytes.Equal(old, data) {
			return nil
		}
	}
	// Keep the unfinished file outside the synchronized manifest directory.
	return atomicfile.Replace(target, filepath.Dir(filepath.Dir(target)), data)
}

func readProjectMetadata(path string, value any) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 32768 {
		return false, errors.New("동기화된 프로젝트 정보가 일치하지 않습니다")
	}
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	return true, json.NewDecoder(io.LimitReader(file, 32768)).Decode(value)
}
