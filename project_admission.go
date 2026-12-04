package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
)

type pendingJoin struct {
	code             connectionCode
	deviceID         string
	name             string
	spaceID          string
	storageDirectory string
	binary           string
}

func (app *App) CreateCode(host string) (InvitationResult, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || app.active.Role != "host" {
		return InvitationResult{}, errors.New("Manager만 연결 코드를 만들 수 있습니다")
	}
	if err := app.invite.replace(); err != nil {
		return InvitationResult{}, err
	}
	app.invite = nil
	active, result, err := app.engine.invite(host, app.invitationPort)
	if err == nil {
		app.invite = active
	}
	return result, err
}

func (app *App) DecideGuest(id string, approve bool) (DesktopState, error) {
	return app.decideGuest(id, approve, "")
}

func (app *App) decideGuest(id string, approve bool, code string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || app.active.Role != "host" {
		return DesktopState{}, errors.New("Manager만 참여 요청을 관리할 수 있습니다")
	}
	if err := app.invite.decide(id, approve, code); err != nil {
		return DesktopState{}, err
	}
	return app.state()
}

func (app *App) RevokeGuest(id string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || app.active.Role != "host" {
		return DesktopState{}, errors.New("Manager만 접근 권한을 해제할 수 있습니다")
	}
	if err := app.engine.revoke(id); err != nil {
		return DesktopState{}, err
	}
	app.invite.block(id)
	return app.state()
}

func guestEntryID(code connectionCode) string {
	hash := sha256.Sum256([]byte(code.DeviceID))
	return code.ProjectID + "-" + hex.EncodeToString(hash[:8])
}

func (app *App) Join(input, binary string) (DesktopState, error) {
	code, err := parseCode(input)
	if err != nil {
		return DesktopState{}, err
	}
	return app.joinInSpace(defaultSpaceID, code, binary)
}

func (app *App) joinInSpace(spaceID string, code connectionCode, binary string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	// A valid code can expire while another operation holds the session lock.
	if code.expired() {
		return DesktopState{}, errCodeExpired
	}
	if err := app.checkSpace(spaceID); err != nil {
		return DesktopState{}, err
	}
	id := guestEntryID(code)
	if entry, err := app.readEntry(id); err == nil {
		spaceID = entry.SpaceID
	} else if !os.IsNotExist(err) {
		return DesktopState{}, err
	}
	status, err := app.engine.start(code.ProjectID, id, "guest", strings.TrimSpace(binary))
	if err != nil {
		return DesktopState{}, err
	}
	name, _ := os.Hostname()
	if !validLabel(name) {
		name = "PC"
	}
	app.waiting = &pendingJoin{code: code, deviceID: status.DeviceID, name: name, spaceID: spaceID, binary: binary}
	result, err := app.checkJoin()
	if err != nil {
		app.stopLocked()
	}
	return result, err
}

func (app *App) CheckJoin() (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.checkJoin()
}

func (app *App) checkJoin() (DesktopState, error) {
	waiting := app.waiting
	if waiting == nil {
		return app.state()
	}
	code := waiting.code
	manifest, err := code.requestJoin(waiting.deviceID, waiting.name, app.engine.syncPort)
	if errors.Is(err, errAdmissionClosed) {
		app.stopLocked()
	}
	if err != nil {
		return DesktopState{}, err
	}
	if manifest == nil {
		return app.state()
	}
	id := guestEntryID(code)
	entry, err := app.readEntry(id)
	if os.IsNotExist(err) {
		entry = ProjectEntry{ID: id, SpaceID: waiting.spaceID, StorageDirectory: waiting.storageDirectory, Role: "guest", HostID: code.DeviceID}
	} else if err != nil {
		return DesktopState{}, err
	} else if entry.Project.displayName() != manifest.displayName() {
		entry.LocalName = ""
	}
	previous := entry.Project
	entry.Project = *manifest
	err = app.assignReceivedFolders(&entry, previous.Folders)
	waiting.storageDirectory = entry.StorageDirectory
	if err != nil {
		return DesktopState{}, err
	}
	if err := app.engine.configure(entry.Project); err != nil {
		return DesktopState{}, err
	}
	if _, err := app.engine.pair(code.DeviceID, net.JoinHostPort(code.Host, strconv.Itoa(code.SyncPort))); err != nil {
		return DesktopState{}, err
	}
	if err := app.storeEntry(&entry, true); err != nil {
		return DesktopState{}, err
	}
	app.active, app.waiting = &entry, nil
	state, err := app.state()
	if err == nil && state.Entry != nil && state.Sync.Running && app.onProjectJoined != nil {
		app.onProjectJoined(state.Entry.ID, waiting.binary)
	}
	return state, err
}

func (ws *App) updateInvitation(project Project) {
	if ws.invite != nil {
		ws.invite.mu.Lock()
		ws.invite.project = project.public()
		ws.invite.mu.Unlock()
	}
}
