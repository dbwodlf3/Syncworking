package desktop

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

type updateProjects struct {
	Version  string
	Projects []lastProject
}

func (d *Desktop) updateProjectsPath() string {
	return filepath.Join(filepath.Dir(d.lastProjectPath), "update-projects.json")
}

func (d *Desktop) saveUpdateProjects(version string) error {
	resume := updateProjects{Version: version}
	for id, ws := range d.snapshot() {
		ws.mu.Lock()
		if ws.waiting != nil {
			ws.mu.Unlock()
			return errors.New("프로젝트 참가 승인을 마치거나 취소한 뒤 업데이트하세요")
		}
		if ws.active != nil {
			ws.engine.mu.Lock()
			if session := ws.engine.active; session != nil {
				resume.Projects = append(resume.Projects, lastProject{ID: id, Binary: session.selectedBinary})
			}
			ws.engine.mu.Unlock()
		}
		ws.mu.Unlock()
	}
	// Open the most recently used project last so it remains selected.
	last, err := d.readLastProject()
	if err != nil {
		return err
	}
	slices.SortFunc(resume.Projects, func(a, b lastProject) int {
		if a.ID != b.ID {
			if a.ID == last.ID {
				return 1
			}
			if b.ID == last.ID {
				return -1
			}
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return atomicfile.WriteJSON(d.updateProjectsPath(), resume)
}

func (d *Desktop) RestoreStartupProjects() (DesktopState, error) {
	path := d.updateProjectsPath()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return d.RestoreLoginProject()
	}
	if err != nil {
		return DesktopState{}, err
	}
	var resume updateProjects
	if err := json.Unmarshal(data, &resume); err != nil {
		return DesktopState{}, err
	}
	// Only the replacement binary consumes the handoff. A second window
	// in the old process must not reopen a project that is shutting down.
	if resume.Version != d.releaseVersion {
		return d.RestoreLoginProject()
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DesktopState{}, nil
		}
		return DesktopState{}, err
	}
	var selected DesktopState
	var failures []error
	for _, project := range resume.Projects {
		state, err := d.OpenProject(project.ID, project.Binary)
		if err == nil {
			selected = state
		} else if !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	return selected, errors.Join(failures...)
}
