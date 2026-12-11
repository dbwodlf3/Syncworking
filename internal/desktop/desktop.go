package desktop

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/dbwodlf3/Syncworking/internal/agentsetup"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/recycle"
)

type fileLauncher interface {
	OpenFile(string) error
	OpenFileManager(string, bool) error
	OpenURL(string) error
}

type Desktop struct {
	launcher                fileLauncher
	peerViewer              viewerCommand
	agentServer             *http.Server
	stopReceiver            func()
	agentSetupUnavailable   bool
	supervisedGuest         *App // The single session owned by the headless Linux supervisor.
	agentMu                 sync.Mutex
	sshPairMu               sync.Mutex
	remoteSetupMu           sync.Mutex
	prepareSSHClient        func() (bool, error)
	activityIndexes         activityIndexes
	root, joinRoot, library string
	ignoreTemplate          string
	releaseVersion          string
	mu                      sync.Mutex
	sessions                map[string]*App
	failures                map[string]string
	fileConflicts           map[string]conflicts.Snapshot
	agentConnections        map[string]map[string][]agentsetup.Status
	agentContacts           map[clientFolder]agentsetup.Contact
	signedInAgents          []agentworker.Agent
	gitOperations           gitrepo.Operations
	done                    chan struct{}
	nearby                  *nearbyDiscovery
	nearbyError             string
	lastProjectPath         string
	loginLaunch             bool
	resumeMu                sync.Mutex
}

type ProjectList struct {
	CanOpenPeerShell      bool                                      `json:",omitempty"`
	CanOpenPeerDesktop    bool                                      `json:",omitempty"`
	AgentSetupUnavailable bool                                      `json:",omitempty"`
	AgentConnections      map[string]map[string][]agentsetup.Status `json:",omitempty"`
	LocalCleanup          bool
	Spaces                []projects.Space
	Projects              []projects.Entry
	Open                  []string
	Waiting               []string
	WaitingSpaces         map[string]string         `json:",omitempty"`
	FileConflicts         map[string][]FileConflict `json:",omitempty"`
}

func (d *Desktop) supportsPeerSSH() bool {
	return runtime.GOOS == "windows" && d.supervisedGuest == nil
}

func (d *Desktop) registry() projects.Store {
	return projects.Store{Directory: d.library, FolderRoot: d.joinRoot}
}

func (d *Desktop) SaveProjectSpace(id, name string) (projects.Space, error) {
	return d.registry().SaveSpace(id, name)
}

func (d *Desktop) ProjectStorage(id, spaceID, name string) (string, error) {
	return d.registry().StoragePath(id, spaceID, name)
}

func (d *Desktop) Projects() (ProjectList, error) {
	spaces, entries, err := d.registry().Catalog()
	if err != nil {
		return ProjectList{}, err
	}
	result := ProjectList{Spaces: spaces, Projects: entries, LocalCleanup: recycle.Supported, AgentSetupUnavailable: d.agentSetupUnavailable, CanOpenPeerDesktop: d.peerViewer != nil, CanOpenPeerShell: runtime.GOOS == "windows"}
	d.mu.Lock()
	result.AgentConnections = d.agentConnections
	for _, entry := range entries {
		if conflicts := d.fileConflicts[entry.ID].Files; len(conflicts) > 0 {
			if result.FileConflicts == nil {
				result.FileConflicts = make(map[string][]FileConflict)
			}
			result.FileConflicts[entry.ID] = conflicts
		}
	}
	d.mu.Unlock()
	for id, ws := range d.snapshot() {
		ws.mu.Lock()
		if ws.active != nil {
			result.Open = append(result.Open, id)
		}
		if ws.waiting != nil {
			result.Waiting = append(result.Waiting, id)
			if result.WaitingSpaces == nil {
				result.WaitingSpaces = make(map[string]string)
			}
			result.WaitingSpaces[id] = ws.waiting.spaceID
		}
		ws.mu.Unlock()
	}
	sort.Strings(result.Open)
	sort.Strings(result.Waiting)
	return result, nil
}

func (d *Desktop) CreateProject(name string, folders []string, binary string) (DesktopState, error) {
	return d.CreateProjectInSpace(projects.DefaultSpaceID, name, folders, binary)
}

func (d *Desktop) CreateProjectInSpace(spaceID, name string, folders []string, binary string) (DesktopState, error) {
	return d.CreateProjectWithFolders(spaceID, name, folders, nil, binary)
}

func (d *Desktop) CreateProjectWithFolders(spaceID, name string, paths, names []string, binary string) (DesktopState, error) {
	if spaceID == "" {
		return DesktopState{}, projects.ErrSpaceMissing
	}
	if len(paths)+len(names) == 0 {
		return DesktopState{}, errors.New("처음 공유할 폴더를 추가하세요")
	}
	entry, err := d.registry().PrepareHostProject(spaceID, name, paths, names)
	if err != nil {
		return DesktopState{}, err
	}
	ws, err := d.session(entry.ID)
	if err != nil {
		return DesktopState{}, err
	}
	defer d.releaseSession(entry.ID, ws, true)
	ws.mu.Lock()
	defer ws.mu.Unlock()
	state, err := ws.startNewProject(entry, binary)
	if err == nil && state.Entry != nil && state.Sync.Running {
		d.rememberLastProject(state.Entry.ID, binary)
	}
	return state, err
}

func (d *Desktop) OpenProject(id, binary string) (DesktopState, error) {
	if _, err := d.registry().Read(id); err != nil {
		return DesktopState{}, err
	}
	ws, err := d.session(id)
	if err != nil {
		return DesktopState{}, err
	}
	defer d.releaseSession(id, ws, true)
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.active != nil {
		return ws.state()
	}
	release, err := ws.store.LockFolderChanges()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	entry, err := ws.store.Read(id)
	if err != nil {
		return DesktopState{}, err
	}
	state, err := ws.open(entry, binary)
	if err == nil && state.Entry != nil && state.Sync.Running {
		d.rememberLastProject(state.Entry.ID, binary)
	}
	return state, err
}

func (d *Desktop) Join(input, binary string) (string, error) {
	return d.JoinInSpace(projects.DefaultSpaceID, input, binary)
}

func (d *Desktop) JoinInSpace(spaceID, input, binary string) (string, error) {
	code, err := parseCode(input)
	if err != nil {
		return "", err
	}
	id := guestEntryID(code)
	ws, err := d.session(id)
	if err != nil {
		return "", err
	}
	defer d.releaseSession(id, ws, true)
	_, err = ws.joinInSpace(spaceID, code, binary)
	return id, err
}

func (d *Desktop) Status(id string) (DesktopState, error) {
	if ws := d.lookup(id); ws != nil {
		state, err := ws.Status()
		if err != nil {
			return state, err
		}
		d.mu.Lock()
		message := d.failures[id]
		d.mu.Unlock()
		if message != "" {
			state.Sync.Error = message
		}
		if state.Entry != nil || state.WaitingID != "" || state.Sync.Error != "" {
			return state, nil
		}
	}
	entry, err := d.registry().Read(id)
	if err != nil {
		if os.IsNotExist(err) {
			d.mu.Lock()
			defer d.mu.Unlock()
			return DesktopState{Sync: SyncStatus{Error: d.failures[id]}}, nil
		}
		return DesktopState{}, err
	}
	return DesktopState{Entry: &entry}, nil
}

func (d *Desktop) StopProject(id string) {
	if ws := d.lookup(id); ws != nil {
		defer d.releaseSession(id, ws, false)
		ws.mu.Lock()
		defer ws.mu.Unlock()
		ws.stopLocked()
	}
	d.forgetLastProject(id)
	d.mu.Lock()
	delete(d.failures, id)
	d.mu.Unlock()
}

func (d *Desktop) RemoveProject(id string) error {
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	ws := d.lookup(id)
	if ws != nil {
		defer d.releaseSession(id, ws, false)
		ws.mu.Lock()
		defer ws.mu.Unlock()
		ws.stopLocked()
	}
	if err := d.disconnectRegistration(id, ws == nil); err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.failures, id)
	delete(d.fileConflicts, id)
	d.mu.Unlock()
	d.forgetLastProject(id)
	return nil
}

func (d *Desktop) disconnectRegistration(id string, releasePort bool) error {
	store := d.registry()
	release, err := store.LockFolderChanges()
	if err != nil {
		return err
	}
	defer release()
	entry, err := store.Read(id)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		profile := projectProfilePath(d.root, entry.Role, entry.ID)
		if active, err := recycle.ProfileInUse(profile); err != nil {
			return err
		} else if active {
			return errOtherInstance
		}
		if err := d.withdrawProjectSSH(entry); err != nil {
			return err
		}
		if recycle.Supported && entry.StorageDirectory != "" {
			if copy, err := d.copyAt(entry.StorageDirectory); err == nil {
				if err = atomicfile.WriteJSON(d.copyReceipt(copy.Path), copy); err != nil {
					return err
				}
			}
		}
	}
	if err = store.Remove(id); err != nil && !os.IsNotExist(err) {
		return err
	}
	if releasePort {
		if err = os.Remove(filepath.Join(d.library, id+".port")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (d *Desktop) CreateCode(id, host string) (InvitationResult, error) {
	ws := d.lookup(id)
	if ws == nil {
		return InvitationResult{}, errors.New("먼저 프로젝트를 여세요")
	}
	return ws.CreateCode(host)
}

func (d *Desktop) DecideGuest(id, device string, approve bool) (DesktopState, error) {
	ws := d.lookup(id)
	if ws == nil {
		return DesktopState{}, errors.New("먼저 프로젝트를 여세요")
	}
	return ws.DecideGuest(device, approve)
}

func (d *Desktop) ApproveGuestWithCode(id, device, code string) (DesktopState, error) {
	ws := d.lookup(id)
	if ws == nil {
		return DesktopState{}, errors.New("먼저 프로젝트를 여세요")
	}
	return ws.decideGuest(device, true, code)
}

func (d *Desktop) RevokeGuest(id, device string) (DesktopState, error) {
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	ws := d.lookup(id)
	if ws == nil {
		return DesktopState{}, errors.New("먼저 프로젝트를 여세요")
	}
	entry, err := d.registry().Read(id)
	if err != nil {
		return DesktopState{}, err
	}
	if entry.Role == "host" {
		if err := d.withdrawSSH(entry, device); err != nil {
			return DesktopState{}, err
		}
	}
	return ws.RevokeGuest(device)
}

func (d *Desktop) RenameProject(id, name string) error {
	return d.UpdateProject(id, "", name)
}

func (d *Desktop) MoveProjectToSpace(id, spaceID string) error {
	if spaceID == "" {
		return projects.ErrSpaceMissing
	}
	ws, unlock := d.lockProject(id)
	defer unlock()
	return ws.updateProject(id, spaceID, "")
}

func (d *Desktop) UpdateProject(id, spaceID, name string) error {
	name = strings.TrimSpace(name)
	if !projects.ValidLabel(name) {
		return errors.New("프로젝트 이름을 1~100자로 입력하세요")
	}
	ws, unlock := d.lockProject(id)
	defer unlock()
	return ws.updateProject(id, spaceID, name)
}

func (d *Desktop) ChangeFolder(id, path, removeID string) (DesktopState, error) {
	return d.changeProjectFolder(id, folderEdit{path: path, removeID: removeID})
}

func (d *Desktop) AddProjectFolder(id, name string) (DesktopState, error) {
	name = strings.TrimSpace(name)
	if !projects.ValidLabel(name) {
		return DesktopState{}, errors.New("폴더 이름을 1~100자로 입력하세요")
	}
	return d.changeProjectFolder(id, folderEdit{name: name})
}

func (d *Desktop) changeProjectFolder(id string, edit folderEdit) (DesktopState, error) {
	ws, unlock := d.lockProject(id)
	defer unlock()
	return ws.changeFolder(id, edit, d.root)
}
