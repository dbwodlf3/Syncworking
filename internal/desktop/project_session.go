package desktop

import (
	"errors"
	"log"
	"reflect"
	"strings"
	"sync"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type App struct {
	sessionUsers    int // Desktop.mu protects callers acquiring this session to start or join.
	engine          *syncEngine
	mu              sync.Mutex
	invite          *invitation
	active          *projects.Entry
	viewers         map[string]desktopViewer // Local viewers for this project, protected by mu.
	waiting         *pendingJoin
	pendingStorage  projects.PendingStorage
	store           projects.Store
	invitationPort  int
	onProjectJoined func(id, binary string)
}

type DesktopState struct {
	Entry        *projects.Entry
	Sync         SyncStatus
	Pending      *AdmissionRequest
	Sent         *SentInvitation
	WaitingID    string
	ApprovalCode string
}

func (app *App) CreateProject(name string, folders []string, binary string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	entry, err := app.store.PrepareHostProject(projects.DefaultSpaceID, name, folders, nil)
	if err != nil {
		return DesktopState{}, err
	}
	return app.startNewProject(entry, binary)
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
	if err := app.store.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
		return DesktopState{}, err
	}
	if _, err := app.startEngine(entry.Project.ID, entry.ID, entry.Role, strings.TrimSpace(binary), entry.Project.Folders); err != nil {
		return DesktopState{}, err
	}
	if err := app.engine.configure(entry.Project); err != nil {
		app.engine.stop()
		return DesktopState{}, err
	}
	app.active = &entry
	if err := app.completeFolderAdds(); err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	if err := app.completeRename(); err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	state, err := app.state()
	if err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	if state.Entry == nil {
		return DesktopState{}, errors.New("프로젝트를 여는 동안 동기화가 중지됐습니다")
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
	app.invite.close()
	app.invite, app.active, app.waiting = nil, nil, nil
	app.pendingStorage = projects.PendingStorage{}
	app.engine.stop()
}

func (app *App) Status() (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.state()
}

var errSyncExited = errors.New("Syncthing 프로세스가 종료됐습니다")

func (app *App) state() (DesktopState, error) {
	snapshot, err := app.engine.status()
	if err != nil {
		return DesktopState{}, err
	}
	if !snapshot.Running {
		if app.active != nil || app.waiting != nil {
			snapshot.Error = errSyncExited.Error()
		}
		app.stopLocked()
		return DesktopState{Sync: snapshot}, nil
	}
	result := DesktopState{Sync: snapshot, Pending: app.invite.pending(), Sent: app.invite.sent()}
	if app.active != nil {
		entry := *app.active
		entry.Project.Folders = append([]projects.Folder(nil), entry.Project.Folders...)
		result.Entry = &entry
	}
	if app.waiting != nil {
		result.WaitingID = app.waiting.deviceID
		if app.waiting.code.VerifyGuest {
			result.ApprovalCode = guestApprovalCode(app.waiting.code.Token, app.waiting.deviceID)
		}
	}
	return result, nil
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
	if len(ws.viewers) > 0 {
		if _, err := ws.refreshDesktopViewers(); err != nil {
			return err
		}
	}
	if ws.waiting != nil {
		_, err := ws.checkJoin()
		return err
	}
	return errors.Join(ws.refreshProject(), ws.engine.publishDeviceMetadata())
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
