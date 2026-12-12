package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type pendingJoin struct {
	code     connectionCode
	deviceID string
	name     string
	spaceID  string
	binary   string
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
	if err := app.closeViewer(id); err != nil {
		return DesktopState{}, err
	}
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
	return app.joinInSpace(projects.DefaultSpaceID, code, binary)
}

func (app *App) joinInSpace(spaceID string, code connectionCode, binary string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	// A valid code can expire while another operation holds the session lock.
	if code.expired() {
		return DesktopState{}, errCodeExpired
	}
	if err := app.store.CheckSpace(spaceID); err != nil {
		return DesktopState{}, err
	}
	id := guestEntryID(code)
	if entry, err := app.store.Read(id); err == nil {
		spaceID = entry.SpaceID
		if err := app.store.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
			return DesktopState{}, err
		}
	} else if !os.IsNotExist(err) {
		return DesktopState{}, err
	}
	status, err := app.startEngine(code.ProjectID, id, "guest", strings.TrimSpace(binary), nil)
	if err != nil {
		return DesktopState{}, err
	}
	app.waiting = &pendingJoin{code: code, deviceID: status.DeviceID, name: app.engine.localDeviceName(), spaceID: spaceID, binary: binary}
	result, err := app.checkJoin()
	if err != nil && (app.waiting != nil || app.active != nil) {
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
	release, err := app.store.LockFolderChanges()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	id := guestEntryID(code)
	entry, err := app.store.Read(id)
	newRegistration := os.IsNotExist(err)
	if newRegistration {
		entry = projects.Entry{ID: id, SpaceID: waiting.spaceID, Role: "guest", HostID: code.DeviceID}
	} else if err != nil {
		return DesktopState{}, err
	} else if entry.Project.Label() != manifest.Label() {
		entry.LocalName = ""
	}
	previous := entry.Project
	entry.Project = *manifest
	if err := app.pendingStorage.Assign(app.store, &entry, previous.Folders); err != nil {
		return DesktopState{}, err
	}
	if err := app.store.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
		return DesktopState{}, err
	}
	if err := app.registerGuest(&entry, code, newRegistration); err != nil {
		// Polling can retry admission before engine configuration. Once the
		// engine might be sharing unsaved paths, stop it before releasing
		// the ownership lock so no other project can claim a live folder.
		app.stopLocked()
		return DesktopState{}, err
	}
	app.active, app.waiting = &entry, nil
	app.pendingStorage = projects.PendingStorage{}
	state, err := app.state()
	if err == nil && state.Entry != nil && state.Sync.Running && app.onProjectJoined != nil {
		app.onProjectJoined(state.Entry.ID, waiting.binary)
	}
	return state, err
}

func (app *App) registerGuest(entry *projects.Entry, code connectionCode, newRegistration bool) error {
	if err := app.engine.configureFolders(entry.Project, newRegistration); err != nil {
		return err
	}
	if err := app.engine.pair(code.DeviceID, net.JoinHostPort(code.Host, strconv.Itoa(code.SyncPort))); err != nil {
		return err
	}
	return app.store.SaveReceived(entry)
}

func (ws *App) updateInvitation(project projects.Project) {
	if ws.invite != nil {
		ws.invite.mu.Lock()
		ws.invite.project = project.ForSharing()
		ws.invite.mu.Unlock()
	}
}
