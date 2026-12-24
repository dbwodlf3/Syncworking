package desktop

import (
	"cmp"
	"errors"
	"log"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type App struct {
	sessionUsers    int // Desktop.mu protects callers acquiring this session to start or join.
	engine          *syncEngine
	mu              sync.Mutex
	invite          admissions
	active          *projects.Entry
	viewers         map[string]desktopViewer // Local viewers for this project, protected by mu.
	waiting         *pendingJoin             // Asks for a project that is new on this PC.
	joining         Join                     // The space and the project name of that join, which outlives waiting.
	reconnect       *pendingReconnect        // Asks a Manager for admission while active keeps syncing.
	joinError       string                   // Why the last reconnect request did not go through.
	managerMissing  time.Time                // When this guest started looking for its Manager.
	managerChecked  time.Time                // The last look. Zero starts over.
	healthChecked   time.Time
	folderLook      *folderLook    // Goes on, or nil.
	summarized      sessionSummary // Of the last state of the open project.
	signIns         []Request      // Requests to sign in to this PC, as of that state.
	published       atomic.Pointer[sessionSummary]
	pendingStorage  projects.PendingStorage
	store           projects.Store
	invitationPort  int
	onProjectJoined func(id, binary string)
}

type DesktopState struct {
	State        string // See summary.
	Entry        *projects.Entry
	Sync         SyncStatus
	Pending      *AdmissionRequest
	Sent         *SentInvitation
	Code         *InvitationResult // The connection code that another PC can still use.
	WaitingID    string            // Set together with Entry while a project on this PC reconnects.
	ApprovalCode string
	// Local deletions are settled before a project reconnects.
	JoinChecking  bool `json:",omitempty"` // Nobody has to approve the request right now.
	JoinDeletions int  `json:",omitempty"` // Waiting for a person to accept them.
	// Where they are, by folder ID.
	JoinDeletionFolders map[string]int `json:",omitempty"`
	ManagerCanReturn    bool           `json:",omitempty"` // It would get them without an answer.
	JoinError           string         `json:",omitempty"`
	ManagerAway         bool           `json:",omitempty"`
	SSHApproved         bool           `json:",omitempty"` // Set while the project is stopped. Otherwise each device says it.
	// Rises with every change to a file on this PC. What the window counted
	// before a change may not hold after it.
	Sequence int64 `json:",omitempty"`
}

func (app *App) startNewProject(entry projects.Entry, binary string) (DesktopState, error) {
	release, err := app.store.LockFolderChanges()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	state, err := app.open(entry, binary)
	if err != nil {
		return DesktopState{}, err
	}
	if err := app.store.Save(entry); err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	return state, nil
}

func (app *App) OpenProject(id, binary string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	release, err := app.store.LockFolderChanges()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	entry, err := app.store.Read(id)
	if err != nil {
		return DesktopState{}, err
	}
	return app.open(entry, binary)
}

func (app *App) open(entry projects.Entry, binary string) (DesktopState, error) {
	// A missing folder starts paused, and followFolders checks it once it is back.
	// It does so even if that is while the engine starts.
	folders, places := reachable(entry.Project.Folders)
	if err := app.store.CheckFolderOwnership(entry.ID, folders); err != nil {
		return DesktopState{}, err
	}
	if _, err := app.startEngine(entry.Project.ID, entry.ID, entry.Role, strings.TrimSpace(binary), folders); err != nil {
		return DesktopState{}, err
	}
	if err := app.engine.configureFolders(entry.Project, places, false); err != nil {
		app.engine.stop()
		return DesktopState{}, err
	}
	app.engine.removeCreated() // The engine can have answered before it had created the last one.
	app.active, app.managerChecked = &entry, time.Time{}
	if err := app.completeFolderChanges(); err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	if err := app.completeRename(); err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	state, err := app.openedState()
	if err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	if state.Entry == nil {
		return DesktopState{}, errors.New("프로젝트를 여는 동안 동기화가 중지됐습니다")
	}
	return state, nil
}

// openedState returns the state of a project that has just been opened. Its
// first scan can delay the engine's replies.
func (app *App) openedState() (DesktopState, error) {
	defer app.publish() // The next refresh holds the session until the engine replies.
	state, err := app.knownState()
	if state.State == stateUnknown {
		state.State, app.summarized = stateStarting, sessionSummary{} // It counts as starting until somebody asks for its state again.
	}
	return state, err
}

// knownState returns the state after something that has succeeded already. The
// engine can be too busy to describe it, for example because it starts the
// folders again. That is no failure, and the next refresh brings the rest.
func (app *App) knownState() (DesktopState, error) {
	state, err := app.state()
	if !engineBusy(err) {
		return state, err
	}
	state = DesktopState{State: stateUnknown, Sync: SyncStatus{Running: true, DeviceID: app.engine.liveDevice()}}
	if app.active != nil {
		entry := *app.active
		state.Entry = &entry
	} else if app.waiting != nil {
		state.State, state.WaitingID, state.ApprovalCode = stateWaiting, app.waiting.deviceID, app.waiting.approvalCode()
	}
	return state, nil
}

func (app *App) Stop() {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.stopLocked()
}

func (app *App) stopLocked() {
	if err := app.reconcileViewers(nil); err != nil {
		log.Printf("closing project desktop viewers: %v", err)
	}
	_ = app.cancelInvitation()
	app.invite.close()
	if app.waiting != nil {
		app.waiting.withdraw()
	}
	app.endReconnect("")
	app.active, app.waiting = nil, nil
	app.healthChecked, app.summarized, app.signIns = time.Time{}, sessionSummary{}, nil
	app.engine.stop()
	app.pendingStorage.Discard(app.store)
}

func (app *App) Status() (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.state()
}

var errSyncExited = errors.New("동기화 엔진이 예기치 않게 종료됐습니다. 동기화를 다시 시작하세요")

func (app *App) state() (DesktopState, error) {
	snapshot, err := app.engine.status()
	if err != nil {
		app.summarized = sessionSummary{state: stateUnknown, halted: app.summarized.halted}
		return DesktopState{}, err
	}
	if !snapshot.Running {
		if app.active != nil || app.waiting != nil {
			snapshot.Error = errSyncExited.Error()
		}
		app.stopLocked()
		return DesktopState{Sync: snapshot}, nil
	}
	result := DesktopState{Sync: snapshot, Pending: app.invite.pending(), Sent: app.invite.sent(), Code: app.invite.openCode()}
	if app.active != nil {
		entry := *app.active
		entry.Project.Folders = append([]projects.Folder(nil), entry.Project.Folders...)
		result.Entry = &entry
		app.markManager(&result)
	}
	for _, folder := range snapshot.Folders {
		result.Sequence += folder.sequence
	}
	result.JoinError = app.joinError
	waiting := app.waiting
	if request := app.reconnect; request != nil {
		waiting = &request.pendingJoin
		result.JoinChecking = request.approved || (!request.pending && app.joinError == "")
		if request.needsAnswer() {
			result.JoinDeletions = request.deletions
			result.JoinDeletionFolders = maps.Clone(request.deletedIn)
			// A PC that took over still knows the Manager that it had before.
			result.ManagerCanReturn = !request.passedOn && slices.ContainsFunc(snapshot.Peers, func(peer Peer) bool {
				return (peer.Manager || peer.ID == app.active.HostID) && !peer.paused && peer.ID != request.code.DeviceID
			})
		}
	}
	if waiting != nil {
		result.WaitingID = waiting.deviceID
		if !result.JoinChecking {
			result.ApprovalCode = waiting.approvalCode()
		}
	}
	result.State = result.summary()
	app.summarized = sessionSummary{state: result.State, reason: result.reason(), halted: result.halted(), devices: countDevices(snapshot.Peers)}
	if app.active != nil {
		app.signIns = signInRequests(app.active.ID, snapshot.Peers)
	}
	return result, nil
}

// exited returns an error if the engine of the session had ended by the time the
// state was read. Reading it then ended the session as well.
func (state DesktopState) exited() error {
	if state.Sync.Running || state.Sync.Error == "" {
		return nil
	}
	return errSyncExited
}

const (
	stateStarting = "starting"
	stateError    = "error"
	stateWaiting  = "waiting" // This PC's request to join is not answered.
	stateStopped  = "stopped"
	stateAlone    = "alone"   // No other PC takes part.
	stateOffline  = "offline" // None of the other PCs is connected.
	stateSyncing  = "syncing"
	stateScanning = "scanning"
	stateCurrent  = "current" // Everything the connected PCs have is here.
	stateUnknown  = "unknown" // The engine runs but does not say.
)

// summary names the one thing to know first about a project, so that every page
// of the window describes it in the same way.
func (state DesktopState) summary() string {
	sync := state.Sync
	folders := func(matches func(FolderStatus) bool) bool { return slices.ContainsFunc(sync.Folders, matches) }
	switch {
	case sync.Starting:
		return stateStarting
	case sync.Error != "", state.reconnectFailed(), folders(func(folder FolderStatus) bool { return folder.Error != "" }):
		return stateError
	case state.WaitingID != "" && state.Entry == nil:
		return stateWaiting
	case !sync.Running:
		return stateStopped
	case len(sync.Peers) == 0:
		return stateAlone
	case !slices.ContainsFunc(sync.Peers, func(peer Peer) bool { return peer.Connected }):
		return stateOffline
	case sync.Remaining > 0, folders(func(folder FolderStatus) bool { return folder.State == "syncing" }):
		return stateSyncing
	case folders(func(folder FolderStatus) bool { return folder.State == "scanning" }):
		return stateScanning
	}
	return stateCurrent
}

// reason says why a project is in the state "error", or what delays the changes
// of one that syncs.
func (state DesktopState) reason() string {
	failed := state.State == stateError
	reason := ""
	if failed {
		reason = cmp.Or(state.Sync.Error, state.JoinError)
	}
	for _, folder := range state.Sync.Folders {
		if failed {
			reason = cmp.Or(reason, folder.Error)
		} else {
			reason = cmp.Or(reason, folder.Warning)
		}
	}
	return reason
}

// halted says why sync goes on only after somebody here has acted. A file that
// another program holds open is no such reason, because that ends by itself.
func (state DesktopState) halted() string {
	reason := state.Sync.Error
	if state.reconnectFailed() {
		reason = cmp.Or(reason, state.JoinError)
	}
	for _, folder := range state.Sync.Folders {
		if folder.stopped() {
			reason = cmp.Or(reason, folder.Error, folder.State)
		}
	}
	return reason
}

// reconnectFailed reports whether a request ended in a way that somebody has to
// know about. Nothing is lost if only the current Manager is back.
func (state DesktopState) reconnectFailed() bool {
	return state.WaitingID == "" && state.JoinError != "" && state.JoinError != errManagerReturned.Error()
}

func (ws *App) refresh() error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	return ws.refreshLocked()
}

func (ws *App) refreshLocked() error {
	// Only the selected project gets foreground status requests. Notice an
	// engine exit on every project without polling its REST API again.
	if ws.active != nil || ws.waiting != nil {
		ws.engine.mu.Lock()
		session := ws.engine.active
		ws.engine.mu.Unlock()
		if session == nil || session.exited() {
			ws.stopLocked()
			return errSyncExited
		}
	}
	ws.invite.prune()
	if ws.waiting != nil {
		state, err := ws.checkJoin()
		return errors.Join(err, state.exited())
	}
	var err error
	if len(ws.viewers) > 0 {
		_, err = ws.refreshDesktopViewers()
	}
	err = errors.Join(err, ws.refreshProject(), ws.engine.publishDeviceMetadata(), ws.checkHealth())
	// A first scan or a large transfer can delay a reply. A project that had to
	// stop needs its reason all the same.
	if engineBusy(err) && ws.active != nil {
		return nil
	}
	return err
}

func (session *syncSession) exited() bool {
	select {
	case <-session.done:
		return true
	default:
		return false
	}
}

func (ws *App) refreshProject() error {
	if ws.active == nil {
		return nil
	}
	// The merge below would undo edits that the change records do not contain yet.
	if err := ws.completeFolderChanges(); err != nil {
		return err
	}
	if err := ws.completeRename(); err != nil {
		return err
	}
	merged, err := ws.engine.mergedProject(ws.active.Project)
	if err != nil {
		return err
	}
	entry := *ws.active
	bindingsChanged := dropFolderBindings(&entry, merged.removed)
	manifest := merged.project
	unchanged := reflect.DeepEqual(manifest, ws.active.Project.ForSharing())
	if unchanged && !bindingsChanged {
		ws.pendingStorage = projects.PendingStorage{}
		return nil
	}
	release, err := ws.store.LockFolderChanges()
	if err != nil {
		return err
	}
	defer release()
	if unchanged {
		// A removal can arrive after the folder disappeared from the manifest.
		if err := ws.store.Save(entry); err != nil {
			return err
		}
		ws.active = &entry
		ws.pendingStorage = projects.PendingStorage{}
		return nil
	}
	if entry.Project.Label() != manifest.Label() {
		entry.LocalName = ""
	}
	entry.Project = manifest
	if err := ws.pendingStorage.Assign(ws.store, &entry, ws.active.Project.Folders); err != nil {
		return err
	}
	foldersChanged := !reflect.DeepEqual(ws.active.Project.Folders, entry.Project.Folders)
	if foldersChanged {
		if err := ws.store.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
			return err
		}
		if err := ws.engine.configure(entry.Project); err != nil {
			return ws.rollbackFolders(err, ws.active.Project)
		}
	} else if err := ws.engine.renameProject(entry.Project); err != nil {
		return err
	}
	if err := ws.store.SaveReceived(&entry); err != nil {
		if foldersChanged {
			return ws.rollbackFolders(err, ws.active.Project)
		}
		return errors.Join(err, ws.engine.renameProject(ws.active.Project))
	}
	ws.pendingStorage = projects.PendingStorage{}
	ws.active = &entry
	ws.updateInvitation(entry.Project)
	return nil
}
