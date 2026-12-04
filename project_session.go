package main

import (
	"errors"
	"reflect"
	"strings"
	"sync"
)

type App struct {
	engine          *syncEngine
	mu              sync.Mutex
	invite          *invitation
	active          *ProjectEntry
	waiting         *pendingJoin
	joinRoot        string
	library         string
	invitationPort  int
	onProjectJoined func(id, binary string)
}

type DesktopState struct {
	Entry        *ProjectEntry
	Sync         SyncStatus
	Pending      *AdmissionRequest
	Sent         *SentInvitation
	WaitingID    string
	ApprovalCode string
}

func (app *App) CreateProject(name string, folders []string, binary string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	entry, err := app.prepareHostProject(defaultSpaceID, name, folders, nil)
	if err != nil {
		return DesktopState{}, err
	}
	return app.startNewProject(entry, binary)
}

func (app *App) startNewProject(entry ProjectEntry, binary string) (DesktopState, error) {
	state, err := app.open(entry, binary)
	if err != nil {
		return DesktopState{}, err
	}
	if err := app.saveEntry(entry); err != nil {
		app.stopLocked()
		return DesktopState{}, err
	}
	return state, nil
}

func (app *App) OpenProject(id, binary string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	entry, err := app.readEntry(id)
	if err != nil {
		return DesktopState{}, err
	}
	return app.open(entry, binary)
}

func (app *App) open(entry ProjectEntry, binary string) (DesktopState, error) {
	if _, err := app.engine.start(entry.Project.ID, entry.ID, entry.Role, strings.TrimSpace(binary)); err != nil {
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
	return app.state()
}

func (app *App) Stop() {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.stopLocked()
}

func (app *App) stopLocked() {
	app.invite.close()
	app.invite, app.active, app.waiting = nil, nil, nil
	app.engine.stop()
}

func (app *App) Status() (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.state()
}

func (app *App) state() (DesktopState, error) {
	snapshot, err := app.engine.status()
	if err != nil {
		return DesktopState{}, err
	}
	if !snapshot.Running {
		app.stopLocked()
		return DesktopState{Sync: snapshot}, nil
	}
	result := DesktopState{Sync: snapshot, Pending: app.invite.pending(), Sent: app.invite.sent()}
	if app.active != nil {
		entry := *app.active
		entry.Project.Folders = append([]ProjectFolder(nil), entry.Project.Folders...)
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
	if ws.waiting != nil {
		_, err := ws.checkJoin()
		return err
	}
	return errors.Join(ws.refreshProject(), ws.engine.publishActivity())
}

func (ws *App) refreshProject() error {
	if ws.active == nil {
		return nil
	}
	if err := ws.completeRename(); err != nil {
		return err
	}
	manifest, err := ws.engine.mergedProject(ws.active.Project)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(manifest, ws.active.Project.public()) {
		return nil
	}
	entry := *ws.active
	if entry.Project.displayName() != manifest.displayName() {
		entry.LocalName = ""
	}
	entry.Project = manifest
	if err := ws.assignReceivedFolders(&entry, ws.active.Project.Folders); err != nil {
		return err
	}
	if !reflect.DeepEqual(ws.active.Project.Folders, entry.Project.Folders) {
		if err := ws.engine.configure(entry.Project); err != nil {
			return errors.Join(err, ws.engine.configure(ws.active.Project))
		}
	} else if err := ws.engine.renameProject(entry.Project); err != nil {
		return err
	}
	if err := ws.storeEntry(&entry, true); err != nil {
		return err
	}
	ws.active = &entry
	ws.updateInvitation(entry.Project)
	return nil
}
