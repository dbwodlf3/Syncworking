package desktop

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/dbwodlf3/Syncworking/internal/agentsetup"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/recycle"
)

// fileLauncher opens things in the user's other apps.
type fileLauncher interface {
	OpenFile(path string) error // Opens a folder as well.
	ShowInFolder(path string) error
	OpenURL(url string) error
}

type Desktop struct {
	launcher                fileLauncher
	language                string // Chosen in the page, for native text. Guarded by mu.
	languagePath            string
	peerViewer              viewerCommand
	openWindow              func(setup []string) error // Set by the desktop app, which has a window to show.
	unsavedInput            atomic.Bool                // See SetUnsavedInput.
	callAttention           func()                     // Points the user to that window without taking the focus.
	agentServer             *http.Server
	stopReceiver            func()
	agentSetupUnavailable   bool
	supervisedGuest         *App // The single session owned by the headless Linux supervisor.
	agentMu                 sync.Mutex
	coordinationMu          sync.Mutex
	modelPool               sessionPool
	taskRecords             manifest.Cache[AgentTask]
	taskClosureRecords      manifest.Cache[taskClosure]
	questionRecords         manifest.Cache[storedQuestion]
	answerRecords           manifest.Cache[storedAnswer]
	sshPairMu               sync.Mutex
	secretMu                sync.Mutex
	load                    hostload.Sampler
	lent                    lending
	borrowed                borrowing
	installMu               sync.Mutex // One installer at a time. It can wait minutes for the user.
	receiving               receiverGate
	remoteSetupMu           sync.Mutex // Serializes granting and withdrawing SSH access.
	prepareSSHClient        func() (bool, error)
	sshAccount              func() (sshHostAccount, error)
	activityIndexes         activityIndexes
	root, joinRoot, library string
	stateDir                string // Holds the settings of registered programs, among others.
	ignoreTemplate          string
	releaseVersion          string
	sessionMu               sync.Mutex // Serializes session creation with edits to unopened projects.
	mu                      sync.Mutex
	sessions                map[string]*App
	starting                map[string]int
	failures                map[string]sessionFailure
	restoreFailed           atomic.Bool // Projects that should run by themselves do not.
	fileConflicts           map[string]conflicts.Snapshot
	conflictsSearched       bool // All projects were searched once.
	agentMonitor            *connectionMonitor
	agentConnections        map[string]map[string][]agentsetup.Status
	agentContacts           map[clientFolder]agentsetup.Contact
	signedInAgents          []agentworker.Agent                 // Nil until the first look.
	profileProblems         map[string][]handoff.ProfileProblem // By folder ID.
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
	CanAllowCommands      bool                                      `json:",omitempty"`
	AgentSetupUnavailable bool                                      `json:",omitempty"`
	AgentConnections      map[string]map[string][]agentsetup.Status `json:",omitempty"`
	LocalCleanup          bool
	Spaces                []projects.Space
	Projects              []projects.Entry
	Unreadable            []projects.UnreadableProject `json:",omitempty"` // Damaged registrations, which RemoveProject can still remove.
	States                map[string]string            // By project or join; see DesktopState.summary. The others are stopped.
	Reasons               map[string]string            // Why the state is "error", or what delays the changes of a project.
	Devices               map[string]DeviceCount       // Of the projects that sync now.
	Joins                 []Join                       `json:",omitempty"`
	Requests              []Request                    `json:",omitempty"`
	FileConflicts         map[string][]FileConflict    `json:",omitempty"`
	SearchingConflicts    bool                         `json:",omitempty"` // The first search since the start of the app goes on.
	// Commands of other PCs on this one, by project and device.
	Commands map[string]map[string]PeerCommands `json:",omitempty"`
	// Compute profiles that this PC rejected, by folder ID.
	ProfileProblems map[string][]handoff.ProfileProblem `json:",omitempty"`
}

// DeviceCount counts the other devices of a project that this PC connects to.
type DeviceCount struct {
	Connected, Total int
	NeedsInvite      bool `json:",omitempty"` // A guest whose Manager has to approve it again.
}

func countDevices(peers []Peer) DeviceCount {
	var count DeviceCount
	for _, peer := range peers {
		if peer.Replaced {
			continue
		}
		count.Total++
		if peer.Connected {
			count.Connected++
		} else if peer.NeedsInvite {
			count.NeedsInvite = true
		}
	}
	return count
}

// Join is this PC's request to join a project. Reason says why one ended
// without a project; StopProject dismisses it.
type Join struct{ ID, SpaceID, Name, Reason string }

type sessionFailure struct {
	message string
	joining Join
	passing bool // A request to join goes on by itself once the Manager can be reached.
}

func (d *Desktop) supportsPeerSSH() bool {
	return runtime.GOOS == "windows" && d.supervisedGuest == nil
}

func (d *Desktop) supportsPeerSecrets() bool {
	return runtime.GOOS == "windows" && d.supervisedGuest == nil && d.nearby != nil
}

func (d *Desktop) registry() projects.Store {
	return projects.Store{Directory: d.library, FolderRoot: d.joinRoot, EngineFolders: d.engineFolders}
}

func (d *Desktop) SaveProjectSpace(id, name string) (projects.Space, error) {
	return d.registry().SaveSpace(id, name)
}

func (d *Desktop) RemoveProjectSpace(id string) error {
	for _, ws := range d.snapshot() {
		if session := ws.summary(); session.waiting && session.joining.SpaceID == id {
			return errors.New("참여 승인을 기다리는 프로젝트가 있는 스페이스는 삭제할 수 없습니다. 참여를 마치거나 취소한 뒤 다시 시도하세요")
		}
	}
	return d.registry().RemoveSpace(id)
}

func (d *Desktop) ProjectStorage(id, spaceID, name string) (string, error) {
	return d.registry().StoragePath(id, spaceID, name)
}

func (d *Desktop) Projects() (ProjectList, error) {
	catalog, err := d.registry().Catalog()
	if err != nil {
		return ProjectList{}, err
	}
	result := ProjectList{Spaces: catalog.Spaces, Projects: catalog.Projects, Unreadable: catalog.Unreadable, States: make(map[string]string), Reasons: make(map[string]string), Devices: make(map[string]DeviceCount), LocalCleanup: recycle.Supported, AgentSetupUnavailable: d.agentSetupUnavailable, CanOpenPeerDesktop: d.peerViewer != nil, CanOpenPeerShell: runtime.GOOS == "windows",
		CanAllowCommands: d.supportsPeerRuns(), Commands: d.peerCommands(catalog)}
	addJoin := func(id, reason string, join Join) {
		join.ID, join.Reason = id, reason
		result.Joins = append(result.Joins, join)
	}
	for id, ws := range d.snapshot() {
		session := ws.summary()
		if session.state != "" {
			result.States[id] = session.state
		}
		if session.reason != "" {
			result.Reasons[id] = session.reason
		}
		if session.running {
			result.Devices[id] = session.devices
		}
		if session.waiting {
			addJoin(id, "", session.joining)
		}
		result.Requests = append(result.Requests, session.requests...)
	}
	slices.SortFunc(result.Requests, compareRequests)
	listed := make(map[string]bool)
	for _, join := range result.Joins {
		listed[join.ID] = true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	result.AgentConnections = d.agentConnections
	result.ProfileProblems = d.profileProblems
	result.SearchingConflicts = !d.conflictsSearched
	for _, project := range catalog.Unreadable {
		listed[project.ID] = true
	}
	for _, entry := range catalog.Projects {
		listed[entry.ID] = true
		if conflicts := d.fileConflicts[entry.ID].Files; len(conflicts) > 0 {
			if result.FileConflicts == nil {
				result.FileConflicts = make(map[string][]FileConflict)
			}
			result.FileConflicts[entry.ID] = conflicts
		}
	}
	for id, failure := range d.failures {
		result.States[id], result.Reasons[id] = stateError, failure.message
		if !listed[id] {
			addJoin(id, failure.message, failure.joining)
		}
	}
	for id := range d.starting {
		result.States[id] = stateStarting
		delete(result.Reasons, id)
	}
	slices.SortFunc(result.Joins, func(a, b Join) int { return strings.Compare(a.ID, b.ID) })
	return result, nil
}

func (d *Desktop) CreateProjectWithFolders(spaceID, name string, paths, names []string, binary string) (DesktopState, error) {
	if spaceID == "" {
		return DesktopState{}, projects.ErrSpaceMissing
	}
	if len(paths)+len(names) == 0 {
		return DesktopState{}, errors.New("처음 공유할 폴더를 추가하세요")
	}
	// Report a missing engine before creating directories for the project.
	if _, err := locateSyncthing(strings.TrimSpace(binary)); err != nil {
		return DesktopState{}, err
	}
	var created projects.PendingStorage
	entry, err := created.PrepareHostProject(d.registry(), spaceID, name, paths, names)
	if err != nil {
		return DesktopState{}, err
	}
	state, err := d.startNewProject(entry, binary)
	if err != nil {
		created.Discard(d.registry())
	}
	return state, err
}

func (d *Desktop) startNewProject(entry projects.Entry, binary string) (DesktopState, error) {
	if err := checkSharedFolders(entry.Project.Folders, d.root); err != nil {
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
	if ws.summary().state == "" {
		defer d.markStarting(id)()
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.active != nil {
		// An engine that has just ended leaves the session open until now.
		if state, err := ws.knownState(); err != nil || state.Sync.Running {
			return state, err
		}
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
	d.setSessionFailure(id, ws, err)
	if err == nil && state.Entry != nil && state.Sync.Running {
		d.rememberLastProject(state.Entry.ID, binary)
	}
	return state, err
}

func (d *Desktop) JoinInSpace(spaceID, input, binary string) (string, error) {
	return d.join(spaceID, input, binary, "")
}

// join keeps the offered project name, which only a direct invitation has.
func (d *Desktop) join(spaceID, input, binary, name string) (string, error) {
	code, err := parseCode(input)
	if err != nil {
		return "", err
	}
	entry, err := d.joinedProject(code)
	if err != nil {
		return "", err
	}
	if entry != nil {
		// Reconnecting shares the files that are already on this PC. A person
		// confirms that in the window. An agent only gets back to the Manager
		// that the PC follows anyway, and its tools tell it to ask first.
		if entry.CanManage() || !followsInviter(*entry, code) {
			return "", errProjectOnThisPC
		}
		return entry.ID, d.reconnectProject(*entry, code, binary)
	}
	id := guestEntryID(code)
	ws, err := d.session(id)
	if err != nil {
		return "", err
	}
	defer d.releaseSession(id, ws, true)
	_, err = ws.joinInSpace(spaceID, code, binary, name)
	return id, err
}

func (d *Desktop) Status(id string) (DesktopState, error) {
	var state DesktopState
	if d.isStarting(id) {
		// The session stays locked until its engine is ready.
		state.Sync.Starting = true
	} else if ws := d.lookup(id); ws != nil {
		ws.mu.Lock()
		wasWaiting := ws.waiting != nil
		var err error
		state, err = ws.state()
		if state.Sync.Error != "" {
			d.setSessionFailure(id, ws, errSyncExited)
		}
		ws.mu.Unlock()
		if err != nil {
			return state, err
		}
		if wasWaiting && state.Sync.Error != "" {
			d.releaseSession(id, ws, false)
		}
	}
	if !state.Sync.Starting {
		d.mu.Lock()
		state.Sync.Error = d.failures[id].message
		d.mu.Unlock()
	}
	state.State = state.summary()
	if state.Entry != nil || state.WaitingID != "" {
		return state, nil
	}
	// A failed engine still has a local project. Keep the folders, settings
	// and restart action available alongside the failure.
	entry, err := d.registry().Read(id)
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return DesktopState{}, err
	}
	state.Entry = &entry
	state.SSHApproved = d.grantsSSH(entry)
	state.Sync.DeviceID = profileDeviceID(projectProfilePath(d.root, entry.Role, entry.ID))
	return state, nil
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
	if projects.ValidEntryID(id) {
		// The commands of other PCs end at once, although another change can hold the
		// project for minutes. The same step below tells if something remains.
		_ = d.withdrawRuns(projects.EntryFromID(id), "")
	}
	// The next lock can be taken for minutes as well. A person can have chosen to
	// keep what was deleted here on the other PCs, so nothing is sent until then.
	if ws := d.lookup(id); ws != nil {
		ws.Stop()
	}
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	defer d.holdRunDecisions()()
	d.sessionMu.Lock()
	ws := d.lookup(id)
	if ws != nil {
		d.sessionMu.Unlock()
		defer d.releaseSession(id, ws, false)
		ws.mu.Lock()
		defer ws.mu.Unlock()
		ws.stopLocked()
	} else {
		defer d.sessionMu.Unlock()
	}
	entry, err := d.disconnectRegistration(id, ws == nil)
	if err != nil {
		return err
	}
	d.mu.Lock()
	delete(d.failures, id)
	delete(d.fileConflicts, id)
	d.mu.Unlock()
	dir := d.projectManifestDir(entry)
	d.taskRecords.Forget(dir)
	d.taskClosureRecords.Forget(dir)
	d.questionRecords.Forget(dir)
	d.answerRecords.Forget(dir)
	handoff.ForgetProject(dir)
	d.activityIndexes.forget(dir)
	d.forgetLastProject(id)
	d.CheckAgentClients() // This also withdraws their settings from the folders right away.
	// The project is gone. An error names only what remains of its access.
	return errors.Join(d.withdrawRuns(entry, ""), d.withdrawProjectSSH(entry))
}

// disconnectRegistration returns what it removed. The ID of a damaged entry
// still leads to its engine and to the SSH access that it granted.
func (d *Desktop) disconnectRegistration(id string, releasePort bool) (projects.Entry, error) {
	store := d.registry()
	release, err := store.LockFolderChanges()
	if err != nil {
		return projects.Entry{}, err
	}
	defer release()
	entry, err := store.Read(id)
	if err != nil {
		entry = projects.EntryFromID(id)
	}
	profile := projectProfilePath(d.root, entry.Role, entry.ID)
	if active, err := recycle.ProfileInUse(profile); err != nil {
		return entry, err
	} else if active {
		return entry, errOtherInstance
	}
	if err := removeBaselines(profile); err != nil {
		return entry, err
	}
	if recycle.Supported && entry.StorageDirectory != "" {
		if copy, err := d.copyAt(entry.StorageDirectory); err == nil {
			if err = atomicfile.WriteJSON(d.copyReceipt(copy.Path), copy); err != nil {
				return entry, err
			}
		}
	}
	if err = store.Remove(id); err != nil && !os.IsNotExist(err) {
		return entry, err
	}
	if releasePort {
		// The project is gone, and what it has allowed others still has to go. A
		// file that stays behind is removed later (releaseStalePort).
		if err = os.Remove(filepath.Join(d.library, id+".port")); err != nil && !os.IsNotExist(err) {
			log.Printf("removing the port of a project: %v", err)
		}
	}
	return entry, nil
}

func (d *Desktop) CreateCode(id, host string) (InvitationResult, error) {
	ws := d.lookup(id)
	if ws == nil {
		return InvitationResult{}, errSyncStopped
	}
	return ws.CreateCode(host)
}

func (d *Desktop) DecideGuest(id, device string, approve bool) (DesktopState, error) {
	ws := d.lookup(id)
	if ws == nil {
		return DesktopState{}, errSyncStopped
	}
	return ws.DecideGuest(device, approve)
}

func (d *Desktop) ApproveGuestWithCode(id, device, code string) (DesktopState, error) {
	ws := d.lookup(id)
	if ws == nil {
		return DesktopState{}, errSyncStopped
	}
	return ws.decideGuest(device, true, code)
}

func (d *Desktop) RevokeGuest(id, device string) (DesktopState, error) {
	if entry, err := d.registry().Read(id); err == nil && entry.CanManage() && deviceIDPattern.MatchString(device) {
		// Its commands end at once, although another change can hold the project for
		// minutes. The same step below tells if something remains.
		_ = d.withdrawRuns(entry, device)
	}
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	defer d.holdRunDecisions()()
	ws := d.lookup(id)
	if ws == nil {
		return DesktopState{}, errSyncStopped
	}
	entry, err := d.registry().Read(id)
	if err != nil {
		return DesktopState{}, err
	}
	state, err := ws.RevokeGuest(device)
	if entry.CanManage() {
		// The device loses the project even if its SSH key cannot be removed.
		err = errors.Join(err, d.withdrawRuns(entry, device), d.withdrawSSH(entry, device))
	}
	return state, err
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

// RelocateFolder points a shared folder at another directory on this PC, for
// example after the user moved it. The other PCs keep their folders as they are.
func (d *Desktop) RelocateFolder(id, folderID, path string) (DesktopState, error) {
	return d.changeProjectFolder(id, folderEdit{moveID: folderID, path: path})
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
