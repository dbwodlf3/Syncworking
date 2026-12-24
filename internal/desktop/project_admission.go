package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type pendingJoin struct {
	code     connectionCode
	deviceID string
	name     string
	spaceID  string
	binary   string
	asking   bool // A request to the Manager is under way.
	failures int  // Requests that failed in a row.
}

// ask sends the request once. A Manager that has not decided returns no project.
func (request *pendingJoin) ask(app *App) (project *projects.Project, err error) {
	port := app.engine.syncPort
	err = request.exchange(app, func() (err error) {
		project, err = request.code.requestJoin(request.deviceID, request.name, port)
		return err
	})
	return project, err
}

// exchange talks to the Manager once. It releases app.mu meanwhile, so the
// request can be withdrawn or replaced.
func (request *pendingJoin) exchange(app *App, talk func() error) error {
	request.asking = true
	app.mu.Unlock()
	err := talk()
	app.mu.Lock()
	request.asking = false
	if err == nil {
		request.failures = 0
		return nil
	}
	request.failures++
	var unreachable unreachableError
	if request.failures == 1 && errors.As(err, &unreachable) {
		log.Printf("joining a project: %v", unreachable.cause)
	}
	return err
}

// ended reports whether a failed request can no longer succeed. The approval
// can still wait at the Manager when this PC wakes up with an expired code.
// Give the network a minute to return.
func (request *pendingJoin) ended(err error) bool {
	return errors.Is(err, errAdmissionClosed) || errors.Is(err, errCodeExpired) && request.failures >= 30
}

// approvalCode is what the person at the Manager has to enter, if anything.
func (request *pendingJoin) approvalCode() string {
	if !request.code.VerifyGuest {
		return ""
	}
	return guestApprovalCode(request.code.Token, request.deviceID)
}

// withdraw tells the Manager that nobody waits for its answer any more. While
// a request is under way, whoever sent it does this afterwards.
func (request *pendingJoin) withdraw() {
	if !request.asking {
		go request.code.decline(request.deviceID)
	}
}

func (app *App) CreateCode(host string) (InvitationResult, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || !app.active.CanManage() {
		return InvitationResult{}, errors.New("Manager만 연결 코드를 만들 수 있습니다")
	}
	if app.invite.busy() {
		return InvitationResult{}, errInvitationPending
	}
	entry, err := app.newInvitation(host, nil)
	if err != nil {
		return InvitationResult{}, err
	}
	if err := app.invite.show(entry); err != nil {
		return InvitationResult{}, err
	}
	return *entry.result(), nil
}

func (app *App) DecideGuest(id string, approve bool) (DesktopState, error) {
	return app.decideGuest(id, approve, "")
}

func (app *App) decideGuest(id string, approve bool, code string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || !app.active.CanManage() {
		return DesktopState{}, errors.New("Manager만 참여 요청을 관리할 수 있습니다")
	}
	// Two Managers can accept an invitation from each other. An approval
	// connects them, which would skip the question about deleted items that
	// this PC's own request still has to settle.
	if approve && app.reconnect != nil && app.reconnect.code.DeviceID == id {
		return DesktopState{}, errOwnRequestOpen
	}
	if err := app.invite.decide(app.engine, id, approve, code); err != nil {
		return DesktopState{}, err
	}
	return app.knownState()
}

func (app *App) RevokeGuest(id string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.active == nil || !app.active.CanManage() {
		return DesktopState{}, errors.New("Manager만 접근 권한을 해제할 수 있습니다")
	}
	if err := app.engine.revoke(id); err != nil {
		return DesktopState{}, err
	}
	app.invite.block(id)
	if app.reconnect != nil && app.reconnect.code.DeviceID == id {
		app.endReconnect("")
	}
	if err := app.closeViewer(id); err != nil {
		return DesktopState{}, err
	}
	return app.knownState()
}

func guestEntryID(code connectionCode) string {
	hash := sha256.Sum256([]byte(code.DeviceID))
	return code.ProjectID + "-" + hex.EncodeToString(hash[:8])
}

// joinInSpace asks for admission to a project that is new on this PC.
func (app *App) joinInSpace(spaceID string, code connectionCode, binary, name string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if err := app.store.CheckSpace(spaceID); err != nil {
		return DesktopState{}, err
	}
	id := guestEntryID(code)
	if _, err := app.store.Read(id); err == nil {
		return DesktopState{}, errProjectOnThisPC
	} else if !os.IsNotExist(err) {
		return DesktopState{}, err
	}
	deviceID := app.engine.liveDevice()
	if deviceID == "" {
		app.stopLocked() // An engine that has just ended leaves the session open.
		status, err := app.startEngine(code.ProjectID, id, "guest", strings.TrimSpace(binary), nil)
		if err != nil {
			return DesktopState{}, err
		}
		deviceID = status.DeviceID
	}
	previous, joining := app.waiting, app.joining
	app.waiting = &pendingJoin{code: code, deviceID: deviceID, name: app.engine.localDeviceName(), spaceID: spaceID, binary: binary}
	app.joining = Join{SpaceID: spaceID, Name: name}
	result, err := app.askToJoin()
	if err != nil && app.active == nil {
		// The caller shows this failure. A request that was open before goes on.
		app.waiting, app.joining = previous, joining
		if previous == nil || app.engine.liveDevice() == "" {
			app.stopLocked()
		}
	}
	return result, err
}

// liveDevice returns the device ID of a running engine.
func (engine *syncEngine) liveDevice() string {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil || engine.active.exited() {
		return ""
	}
	return engine.active.deviceID
}

func (app *App) CheckJoin() (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.checkJoin()
}

func (app *App) checkJoin() (DesktopState, error) {
	state, err := app.askToJoin()
	if err != nil && app.waiting == nil && app.active == nil {
		app.stopLocked()
	}
	return state, err
}

// askToJoin asks the Manager once and registers the project after an approval.
// Nothing waits any more once the request has ended.
func (app *App) askToJoin() (DesktopState, error) {
	waiting := app.waiting
	if waiting == nil || waiting.asking {
		return app.state()
	}
	manifest, err := waiting.ask(app)
	if app.waiting != waiting {
		if app.waiting == nil {
			waiting.withdraw() // This request came after the user gave up.
		}
		return DesktopState{}, nil
	}
	if err != nil {
		if waiting.ended(err) {
			app.waiting = nil
		}
		return DesktopState{}, err
	}
	if manifest == nil {
		return app.knownState() // The Manager has the request.
	}
	release, err := app.store.LockFolderChanges()
	if err != nil {
		return DesktopState{}, err
	}
	defer release()
	// Another Manager can have approved this PC first.
	entries, err := app.store.Projects()
	if err != nil {
		return DesktopState{}, err
	}
	if slices.ContainsFunc(entries, func(entry projects.Entry) bool { return entry.Project.ID == manifest.ID }) {
		app.waiting = nil
		return DesktopState{}, errProjectOnThisPC
	}
	entry := projects.Entry{
		ID: guestEntryID(waiting.code), SpaceID: waiting.spaceID, Role: "guest", HostID: waiting.code.DeviceID, Project: *manifest,
	}
	if err := app.pendingStorage.Assign(app.store, &entry, nil); err != nil {
		return DesktopState{}, err
	}
	if err := app.store.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
		return DesktopState{}, err
	}
	if err := app.registerGuest(&entry, waiting.code); err != nil {
		// Polling can retry admission before engine configuration. Once the
		// engine might be sharing unsaved paths, stop it before releasing
		// the ownership lock so no other project can claim a live folder.
		app.stopLocked()
		return DesktopState{}, err
	}
	app.active, app.waiting, app.managerChecked = &entry, nil, time.Time{}
	app.pendingStorage = projects.PendingStorage{}
	state, err := app.openedState()
	if err == nil && state.Entry != nil && state.Sync.Running && app.onProjectJoined != nil {
		app.onProjectJoined(state.Entry.ID, waiting.binary)
	}
	return state, err
}

func (app *App) registerGuest(entry *projects.Entry, code connectionCode) error {
	if err := app.engine.beginRegistration(code.DeviceID); err != nil {
		return err
	}
	if err := app.engine.configureFolders(entry.Project, nil, true); err != nil {
		return err
	}
	if err := app.engine.pair(code.DeviceID, net.JoinHostPort(code.Host, strconv.Itoa(code.SyncPort))); err != nil {
		return err
	}
	return app.store.SaveReceived(entry)
}

func (ws *App) updateInvitation(project projects.Project) {
	ws.invite.mu.Lock()
	defer ws.invite.mu.Unlock()
	ws.invite.project = project.ForSharing()
}
