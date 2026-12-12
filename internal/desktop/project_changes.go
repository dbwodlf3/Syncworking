package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Each change has its own synced file so edits made on disconnected peers can
// be combined when they meet. Folder IDs are never reused after removal.
type projectChange struct {
	Folder   *projects.Folder `json:",omitempty"`
	RemoveID string           `json:",omitempty"`
	Name     string           `json:",omitempty"`
	Revision uint64           `json:",omitempty"`
}

func (d *Desktop) projectManifestDir(entry projects.Entry) string {
	return filepath.Join(projectProfilePath(d.root, entry.Role, entry.ID), "manifest")
}

func (session *syncSession) writeProjectManifest(project projects.Project) error {
	project = project.ForSharing()
	baseline := filepath.Join(session.manifestDir, "baseline.json")
	if _, err := os.Stat(baseline); os.IsNotExist(err) {
		if err := manifest.Write(baseline, project); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return manifest.Write(filepath.Join(session.manifestDir, "project.json"), project)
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
	return manifest.Write(session.changePath(id), change)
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
	if !projects.ValidChangeID(pending.ID) || !projects.ValidLabel(pending.Name) {
		return errors.New("저장된 프로젝트 이름 변경을 읽을 수 없습니다")
	}
	var existing projectChange
	found, err := manifest.Read(session.changePath(pending.ID), &existing)
	if found || err != nil {
		return err
	}
	merged, err := session.mergeProject(entry.Project)
	if err != nil {
		return err
	}
	return session.publishChange(pending.ID, projectChange{Name: pending.Name, Revision: merged.revision + 1})
}

// A partial manifest can omit an addition temporarily. Only a removal
// record confirms that a local path or checkout binding can be discarded.
type projectMerge struct {
	project  projects.Project
	revision uint64
	removed  map[string]bool
}

func (engine *syncEngine) mergedProject(current projects.Project) (projectMerge, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return projectMerge{project: current.ForSharing()}, nil
	}
	return engine.active.mergeProject(current)
}

func (session *syncSession) mergeProject(current projects.Project) (projectMerge, error) {
	var base projects.Project
	found, err := manifest.Read(filepath.Join(session.manifestDir, "baseline.json"), &base)
	if err == nil && !found && session.role == "guest" {
		found, err = manifest.Read(filepath.Join(session.manifestDir, "project.json"), &base)
	}
	if err != nil {
		return projectMerge{}, err
	}
	if !found {
		base = current.ForSharing()
	}
	if base.ID != current.ID || base.Name != current.Name {
		return projectMerge{}, errors.New("동기화된 프로젝트 정보가 일치하지 않습니다")
	}
	if err := base.Validate(); err != nil {
		return projectMerge{}, err
	}
	base = base.ForSharing()
	files, err := os.ReadDir(session.manifestDir)
	if err != nil {
		return projectMerge{}, err
	}
	folders := base.Folders
	removed := make(map[string]bool)
	var revision uint64
	// os.ReadDir orders filenames, which settles ties between offline renames.
	for _, file := range files {
		name, hasPrefix := strings.CutPrefix(file.Name(), "change-")
		id, hasSuffix := strings.CutSuffix(name, ".json")
		if !hasPrefix || !hasSuffix || !projects.ValidChangeID(id) || !file.Type().IsRegular() {
			continue
		}
		var change projectChange
		present, err := manifest.Read(session.changePath(id), &change)
		if err != nil {
			return projectMerge{}, err
		}
		if !present {
			continue
		}
		switch {
		case change.Folder != nil && projects.ValidLabel(change.Folder.Name) &&
			change.Folder.ID == base.ID+"-"+id:
			folders = append(folders, projects.Folder{ID: change.Folder.ID, Name: change.Folder.Name})
		case change.RemoveID != "":
			if projects.ValidFolderID(base.ID, change.RemoveID) {
				removed[change.RemoveID] = true
			}
		case change.Revision > 0 && change.Revision < ^uint64(0) &&
			change.Revision >= revision && projects.ValidLabel(change.Name):
			revision = change.Revision
			base.SetDisplayName(change.Name)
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
	return projectMerge{project: base, revision: revision, removed: removed}, nil
}
