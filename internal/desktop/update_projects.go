package desktop

import (
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type updateProjects struct {
	Version         string
	Projects        []lastProject
	PreviousVersion string `json:",omitempty"`
	PreviousPID     int    `json:",omitempty"`
}

var errUpdatePostponed = errors.New("the automatic update has to wait")

func (d *Desktop) updateProjectsPath() string {
	return filepath.Join(filepath.Dir(d.lastProjectPath), "update-projects.json")
}

func (d *Desktop) readUpdateProjects() (updateProjects, error) {
	return readNote[updateProjects](d.updateProjectsPath())
}

// readNote drops a note that a power cut damaged. It only helps one
// restart, so it must not stop the later ones.
func readNote[Note any](path string) (Note, error) {
	var note, none Note
	data, err := os.ReadFile(path)
	if err != nil {
		return none, err
	}
	if err := json.Unmarshal(data, &note); err != nil {
		log.Printf("dropping the damaged %s: %v", filepath.Base(path), err)
		return none, errors.Join(os.ErrNotExist, os.Remove(path))
	}
	return note, nil
}

// A failed swap relaunches the previous build, which then reconnects its
// projects too. The process that wrote the note must leave it alone.
func (r updateProjects) canRestore(version string) bool {
	return r.Version == version || (r.PreviousVersion == version && r.PreviousPID != os.Getpid())
}

func (d *Desktop) hasJoinedProject() (bool, error) {
	entries, err := d.registry().Projects()
	return slices.ContainsFunc(entries, func(entry projects.Entry) bool { return !entry.CanManage() }), err
}

// postponedUpdate is about one release. The build that reads Attempts is still
// the earlier one, so none of them installed the release.
type postponedUpdate struct {
	Version  string
	Until    time.Time
	Attempts int `json:",omitempty"`
}

// Security software may block a release every time. Restarting the projects for
// it again and again would be worse than staying on this build.
var updateRetryDelays = []time.Duration{30 * time.Minute, 6 * time.Hour, 24 * time.Hour}

func (d *Desktop) postponedUpdatePath() string {
	return filepath.Join(filepath.Dir(d.lastProjectPath), "postponed-update.json")
}

func (d *Desktop) readPostponedUpdate(version string) (postponedUpdate, error) {
	later, err := readNote[postponedUpdate](d.postponedUpdatePath())
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if later.Version != version {
		later = postponedUpdate{Version: version}
	}
	return later, err
}

func (p postponedUpdate) waiting() bool { return time.Now().Before(p.Until) }

func (p postponedUpdate) givenUp() bool { return p.Attempts > len(updateRetryDelays) }

func (d *Desktop) postponeUpdate(version string, delay time.Duration) error {
	later, err := d.readPostponedUpdate(version)
	if err != nil {
		return err
	}
	later.Until = time.Now().Add(delay).UTC()
	return atomicfile.WriteJSON(d.postponedUpdatePath(), later)
}

func (d *Desktop) recordUpdateAttempt(version string) error {
	later, err := d.readPostponedUpdate(version)
	if err != nil {
		return err
	}
	delay := updateRetryDelays[min(later.Attempts, len(updateRetryDelays)-1)]
	later.Until = time.Now().Add(delay).UTC()
	later.Attempts++
	return atomicfile.WriteJSON(d.postponedUpdatePath(), later)
}

func (d *Desktop) automaticUpdateDue(version string) (bool, error) {
	later, err := d.readPostponedUpdate(version)
	if err != nil || later.waiting() || later.givenUp() {
		return false, err
	}
	return d.hasJoinedProject()
}

// planUpdate says whether this PC restarts into a version by itself and what
// has to end first. Until then the receiver starts no other long work. The
// version is empty while there is nothing to install.
func (d *Desktop) planUpdate(version string) (automatic bool, waiting string) {
	if version != "" {
		due, err := d.automaticUpdateDue(version)
		if err != nil {
			log.Printf("automatic update: %v", err)
		}
		automatic = due
	}
	// A build can take hours. The receiver would stay closed for so long.
	d.receiving.setClosed(automatic && !d.peerRunsActive())
	if !automatic {
		return false, ""
	}
	reasons := d.interruptions()
	d.receiving.setClosed(!reasons.lasting())
	return true, reasons.first()
}

func (d *Desktop) projectsToResume(pending []lastProject) ([]lastProject, error) {
	wanted := map[string]lastProject{}
	for _, p := range pending {
		wanted[p.ID] = p
	}
	for id, ws := range d.snapshot() {
		ws.mu.Lock()
		if ws.active != nil {
			ws.engine.mu.Lock()
			if session := ws.engine.active; session != nil {
				project := lastProject{ID: id, Binary: session.selectedBinary}
				if ws.reconnect == nil {
					project.JoinError = ws.joinError
				}
				wanted[id] = project
			}
			ws.engine.mu.Unlock()
		}
		ws.mu.Unlock()
	}
	last, err := d.readLastProjects()
	if err != nil {
		return nil, err
	}
	// Open them in the same order again, so that the last one remains selected.
	order := func(project lastProject) int { return slices.IndexFunc(last, withID(project.ID)) }
	return slices.SortedFunc(maps.Values(wanted), func(a, b lastProject) int {
		return cmp.Or(cmp.Compare(order(a), order(b)), cmp.Compare(a.ID, b.ID))
	}), nil
}

// The undo operation restores any earlier recovery record if the helper
// could not start and the current process keeps running.
func (d *Desktop) saveUpdateProjects(version string, automatic bool) (func() error, error) {
	if automatic && len(d.interruptions()) != 0 {
		return nil, errUpdatePostponed
	}
	releaseHandoff, err := d.registry().LockUpdateHandoff()
	if err != nil {
		return nil, err
	}
	defer releaseHandoff()
	previous, err := d.readUpdateProjects()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	reopen, err := d.projectsToResume(previous.Projects)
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
		// This PC can have started a command elsewhere since the first look.
		if !due || d.peerRunsActive() {
			return nil, errUpdatePostponed
		}
	}
	// Count the attempt before the restart. The new build may not even start.
	if err := d.recordUpdateAttempt(version); err != nil {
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

// RestoreStartupProjects opens the projects that ran before the app restarted
// into an update. If Windows started the app, it opens those that ran before
// the PC restarted. Each call tries again what the last one could not open.
func (d *Desktop) RestoreStartupProjects() (DesktopState, error) {
	state, err := d.restoreStartupProjects()
	d.restoreFailed.Store(err != nil)
	return state, err
}

func (d *Desktop) restoreStartupProjects() (DesktopState, error) {
	release, err := d.registry().LockUpdateHandoff()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	resume, err := d.readUpdateProjects()
	login := d.loginLaunch.Load()
	switch {
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return DesktopState{}, err
	case err == nil && resume.canRestore(d.releaseVersion):
		// It also has what an earlier try could not open.
	case !login || resume.PreviousPID == os.Getpid():
		return DesktopState{}, nil // A person started the app, or it is about to restart.
	default:
		resume = updateProjects{Version: d.releaseVersion}
	}
	if login {
		last, err := d.readLastProjects()
		if err != nil {
			return DesktopState{}, err
		}
		for _, project := range last {
			if !slices.ContainsFunc(resume.Projects, withID(project.ID)) {
				resume.Projects = append(resume.Projects, project)
			}
		}
	}
	var selected DesktopState
	var failures []error
	var pending []lastProject
	for _, project := range resume.Projects {
		if d.wasStopped(project.ID) {
			continue // Somebody did that since the last try.
		}
		state, err := d.OpenProject(project.ID, project.Binary)
		if err == nil {
			d.repeatJoinError(project)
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
	if login && err == nil {
		d.loginLaunch.Store(false) // The note has what is left to do.
	}
	return selected, errors.Join(append(failures, err)...)
}

// resumeAtLogin is for a start by Windows after somebody has already opened the
// app. The projects go on in the app that runs.
func (d *Desktop) resumeAtLogin() {
	d.loginLaunch.Store(true)
	select {
	case d.restoreAgain <- struct{}{}:
	default: // An earlier call is not answered yet.
	}
}

// repeatJoinError tells once more why a request ended. Nobody may have read it
// before the restart.
func (d *Desktop) repeatJoinError(project lastProject) {
	if ws := d.lookup(project.ID); ws != nil && project.JoinError != "" {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		if ws.active != nil && ws.reconnect == nil {
			ws.joinError = project.JoinError
		}
	}
}
