package desktop

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type updateProjects struct {
	Version         string
	Projects        []lastProject
	PreviousVersion string `json:",omitempty"`
	PreviousPID     int    `json:",omitempty"`
}

var errUpdateAdmission = errors.New("프로젝트 참가 승인을 마치거나 취소한 뒤 업데이트하세요")
var errUpdatePostponed = errors.New("자동 업데이트가 대기 중입니다")

func (d *Desktop) updateProjectsPath() string {
	return filepath.Join(filepath.Dir(d.lastProjectPath), "update-projects.json")
}

func (d *Desktop) readUpdateProjects() (updateProjects, error) {
	var resume updateProjects
	data, err := os.ReadFile(d.updateProjectsPath())
	if err == nil {
		err = json.Unmarshal(data, &resume)
	}
	return resume, err
}

func (r updateProjects) canRestore(version string) bool {
	return r.Version == version || (r.PreviousVersion == version && process.Exited(r.PreviousPID))
}

func (d *Desktop) hasJoinedProject() (bool, error) {
	entries, err := d.registry().Projects()
	return slices.ContainsFunc(entries, func(entry projects.Entry) bool { return entry.Role == "guest" }), err
}

type postponedUpdate struct {
	Version string
	Until   time.Time
}

func (d *Desktop) postponedUpdatePath() string {
	return filepath.Join(filepath.Dir(d.lastProjectPath), "postponed-update.json")
}

func (d *Desktop) postponeUpdate(version string, delay time.Duration) error {
	return atomicfile.WriteJSON(d.postponedUpdatePath(), postponedUpdate{Version: version, Until: time.Now().Add(delay).UTC()})
}

func (d *Desktop) updatePostponed(version string) (bool, error) {
	var later postponedUpdate
	_, err := manifest.Read(d.postponedUpdatePath(), &later)
	return later.Version == version && time.Now().Before(later.Until), err
}

func (d *Desktop) automaticUpdateDue(version string) (bool, error) {
	later, err := d.updatePostponed(version)
	if err != nil || later {
		return false, err
	}
	return d.hasJoinedProject()
}

func (d *Desktop) projectsToResume(pending []lastProject, automatic bool) ([]lastProject, error) {
	wanted := map[string]lastProject{}
	for _, p := range pending {
		wanted[p.ID] = p
	}
	for id, ws := range d.snapshot() {
		ws.mu.Lock()
		if ws.waiting != nil || (automatic && (ws.invite.pending() != nil || ws.invite.sent() != nil)) {
			ws.mu.Unlock()
			return nil, errUpdateAdmission
		}
		if ws.active != nil {
			ws.engine.mu.Lock()
			if session := ws.engine.active; session != nil {
				wanted[id] = lastProject{ID: id, Binary: session.selectedBinary}
			}
			ws.engine.mu.Unlock()
		}
		ws.mu.Unlock()
	}
	result := slices.Collect(maps.Values(wanted))
	// Open the most recently used project last so it remains selected.
	last, err := d.readLastProject()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(result, func(a, b lastProject) int {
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
	return result, nil
}

// The undo operation restores any earlier recovery record if the helper
// could not start and the current process keeps running.
func (d *Desktop) saveUpdateProjects(version string, automatic bool) (func() error, error) {
	releaseHandoff, err := d.registry().LockUpdateHandoff()
	if err != nil {
		return nil, err
	}
	defer releaseHandoff()
	previous, err := d.readUpdateProjects()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if previous.PreviousPID != 0 && !previous.canRestore(d.releaseVersion) && !process.Exited(previous.PreviousPID) {
		return nil, errUpdatePostponed
	}
	reopen, err := d.projectsToResume(previous.Projects, automatic)
	if err != nil {
		return nil, err
	}
	// Serialize enrollment and the durable handoff across app instances.
	// Session locks are released before acquiring the folder catalog lock.
	release, err := d.registry().LockFolderChanges()
	if err != nil {
		return nil, err
	}
	defer release()
	if automatic {
		due, err := d.automaticUpdateDue(version)
		if err != nil {
			return nil, err
		}
		if !due {
			return nil, errUpdatePostponed
		}
	}
	// A helper may have to relaunch the old image. Give it time to serve its
	// projects before another unattended attempt at this same release.
	if err := d.postponeUpdate(version, 30*time.Minute); err != nil {
		return nil, err
	}
	resume := updateProjects{Version: version, PreviousVersion: d.releaseVersion, PreviousPID: os.Getpid(), Projects: reopen}
	if err := atomicfile.WriteJSON(d.updateProjectsPath(), resume); err != nil {
		return nil, err
	}
	return func() error { return d.undoUpdateProjects(resume, previous) }, nil
}

func (d *Desktop) undoUpdateProjects(resume, previous updateProjects) error {
	unlock, err := d.registry().LockUpdateHandoff()
	if err != nil {
		return err
	}
	defer unlock()
	current, err := d.readUpdateProjects()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || current.Version != resume.Version || current.PreviousPID != resume.PreviousPID {
		return err
	}
	if previous.Version != "" {
		return atomicfile.WriteJSON(d.updateProjectsPath(), previous)
	}
	return os.Remove(d.updateProjectsPath())
}

func (d *Desktop) RestoreStartupProjects() (DesktopState, error) {
	release, err := d.registry().LockUpdateHandoff()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	resume, err := d.readUpdateProjects()
	if errors.Is(err, os.ErrNotExist) {
		return d.RestoreLoginProject()
	}
	if err != nil {
		return DesktopState{}, err
	}
	// A failed swap can relaunch the previous image. Reconnect its projects
	// too, once the process that wrote the handoff has actually exited.
	if !resume.canRestore(d.releaseVersion) {
		return d.RestoreLoginProject()
	}
	var selected DesktopState
	var failures []error
	var pending []lastProject
	for _, project := range resume.Projects {
		state, err := d.OpenProject(project.ID, project.Binary)
		if err == nil {
			selected = state
		} else if _, lookup := d.registry().Read(project.ID); !errors.Is(lookup, os.ErrNotExist) {
			pending = append(pending, project)
			failures = append(failures, err)
		}
	}
	if len(pending) > 0 {
		resume.Projects = pending
		err = atomicfile.WriteJSON(d.updateProjectsPath(), resume)
	} else {
		err = os.Remove(d.updateProjectsPath())
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	}
	return selected, errors.Join(append(failures, err)...)
}
