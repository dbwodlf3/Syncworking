package desktop

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	// Syncthing needs a few seconds to connect after it starts. The UI offers a
	// takeover only when the Manager stays unreachable for longer than that.
	managerAwayDelay = 15 * time.Second
	// A member that starts the project again connects on its own. Its invitation
	// needs an approval only when that takes longer.
	memberReturnDelay = 10 * time.Second
	// A folder on an unplugged drive would otherwise be scanned over and over.
	reconnectRetryDelay = 30 * time.Second
	// Hashing new files can take hours. Stopping the project ends the wait.
	scanLimit = 24 * time.Hour
)

var (
	errManagerConnected = errors.New("Manager PC가 연결되어 있습니다. 다른 PC는 Manager PC에서 초대하세요")
	errManagerReturned  = errors.New("Manager PC가 다시 연결되어 참여 요청을 취소했습니다")
	errDeletionsSent    = errors.New("답하기 전에 이전 Manager가 다시 연결되어 참여 요청을 취소했습니다. 이 PC에서 지우거나 옮긴 항목은 다른 PC에서도 삭제됩니다")
	errAlreadyInProject = errors.New("이미 이 프로젝트에 참여 중인 기기입니다")
	errProjectOnThisPC  = errors.New("이미 이 PC에 있는 프로젝트입니다. Syncworking 앱에서 초대를 수락하면 기존 폴더로 다시 연결합니다")
	errOwnInvitation    = errors.New("이 PC에서 보낸 초대입니다. 초대할 PC에서 수락하세요")
	errInviteExpired    = errors.New("초대가 만료됐습니다")
	errOwnRequestOpen   = errors.New("이 PC가 같은 기기에 보낸 참여 요청이 아직 진행 중입니다. 먼저 그 요청을 완료하거나 취소하세요. 취소한 뒤 승인하면 이 PC에서 지우거나 옮긴 항목이 확인 없이 그 기기에서도 삭제됩니다")
	errProjectFolder    = errors.New("폴더를 열 수 없습니다. 폴더 위치를 확인하세요")
)

// pendingReconnect asks a Manager to admit a project that is already on this
// PC. The session lock protects the fields below poll.
type pendingReconnect struct {
	pendingJoin
	profile    string     // The directory with the certificate of this device.
	poll       sync.Mutex // Held during a request or a check of the local files.
	registered bool       // The inviting PC is a device here and can connect on its own.
	connected  bool       // It shares the project with this PC.
	unclear    bool       // A busy engine cannot tell whether it does.
	pending    bool       // A person has to approve the request there.
	approved   bool
	listed     time.Time               // The inviting PC was last asked for its files.
	files      map[string][]listedItem // The answer by shared folder, nil for one that is unavailable there.
	versions   map[string][]string     // What it last had of the items that were deleted here, by folder ID and path.
	deletions  int                     // Items deleted here that the other PCs can still have.
	deletedIn  map[string]int          // The same by folder ID.
	accepted   map[string]int          // Those that a person agreed to apply to the other PCs.
	passedOn   bool                    // The previous Manager was connected before the question and got them.
	complete   bool                    // It had all those of the open question when it left.
	retry      time.Time               // No attempt before this time.
}

// needsAnswer reports whether a folder has more deletions than a person agreed
// to. The question names the folders, so an answer covers no other one.
func (request *pendingReconnect) needsAnswer() bool {
	for folder, deletions := range request.deletedIn {
		if deletions > request.accepted[folder] {
			return true
		}
	}
	return false
}

// look notes how the inviting PC is registered here.
func (request *pendingReconnect) look(peers []Peer) {
	request.registered, request.connected, request.unclear = false, false, false
	for _, peer := range peers {
		if peer.ID == request.code.DeviceID {
			request.registered, request.connected = !peer.paused, peer.confirmed
			request.unclear = peer.Connected && !peer.confirmed
		}
	}
}

// endReconnect gives up the request. An approved one has nothing to withdraw.
func (app *App) endReconnect(reason string) {
	if app.reconnect != nil && !app.reconnect.approved {
		app.reconnect.withdraw()
	}
	app.reconnect, app.joinError = nil, reason
}

// isManager reports whether a peer admitted this PC. A guest has no other
// peers. Its HostID is missing in older entries and names the previous Manager
// if the app closed while it changed Managers.
func isManager(entry projects.Entry, peer string, peers int) bool {
	return !entry.CanManage() && (entry.HostID == peer || peers == 1)
}

// markManager shows which device admitted this PC. A Manager that left, was
// switched off or revoked this PC looks the same from here.
func (app *App) markManager(state *DesktopState) {
	now, connected := time.Now(), false
	for i := range state.Sync.Peers {
		peer := &state.Sync.Peers[i]
		peer.NeedsInvite = peer.paused && (app.reconnect == nil || app.reconnect.code.DeviceID != peer.ID)
		peer.Manager = isManager(*app.active, peer.ID, len(state.Sync.Peers))
		connected = connected || peer.Manager && peer.Connected
		app.managerReturned(*peer)
	}
	// Nobody looks at the Manager while another project is selected, so the
	// wait starts over after a pause.
	if connected || now.Sub(app.managerChecked) >= managerAwayDelay {
		app.managerMissing = now
	}
	app.managerChecked = now
	state.ManagerAway = !app.active.CanManage() && app.reconnect == nil && now.Sub(app.managerMissing) >= managerAwayDelay
}

// managerReturned ends a request to another Manager if the previous one is
// connected. A PC follows another Manager only while its own is away. One that
// took over can belong to both, so there the request only ends if the previous
// Manager comes back for deletions that the open question is about.
func (app *App) managerReturned(peer Peer) {
	request := app.reconnect
	if request == nil || request.code.DeviceID == peer.ID || !peer.Manager && peer.ID != app.active.HostID {
		return
	}
	asked := request.needsAnswer()
	switch {
	case !asked && !peer.Manager:
		request.passedOn = peer.Connected // Also if a busy engine cannot confirm it.
	case asked && request.passedOn && !request.complete && !peer.Connected:
		request.complete = !app.engine.lacksDeletions(peer, request.deletedIn)
		request.passedOn = request.complete
	case asked && peer.confirmed && !request.passedOn:
		app.endReconnect(errDeletionsSent.Error()) // It got them with the list of this PC's files.
	case peer.confirmed && peer.Manager:
		app.endReconnect(errManagerReturned.Error())
	}
}

// TakeOverProject makes this PC a Manager of a project it joined. The device
// identity, folders and shared records stay as they are. The previous Manager
// also stays registered here, so a PC that was only switched off reconnects
// instead of continuing on its own.
func (d *Desktop) TakeOverProject(id string) (DesktopState, error) {
	ws := d.lookup(id)
	if ws == nil {
		return DesktopState{}, errSyncStopped
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	state, err := ws.state()
	if err != nil {
		return DesktopState{}, err
	}
	if state.Entry == nil {
		return DesktopState{}, errSyncStopped
	}
	if state.Entry.CanManage() {
		return state, nil
	}
	entry := *ws.active
	entry.Manages = true
	for _, peer := range state.Sync.Peers {
		if peer.Manager && peer.Connected {
			return DesktopState{}, errManagerConnected
		}
		if peer.Manager {
			entry.HostID = peer.ID // Not every entry names the current one, see isManager.
		}
	}
	if err := ws.store.Save(entry); err != nil {
		return DesktopState{}, err
	}
	ws.active = &entry
	ws.endReconnect("")
	return ws.knownState()
}

// Deletions are items that were deleted or moved on this PC and that others can
// still have.
type Deletions struct {
	Count     int
	Folders   map[string]int // The same by folder ID.
	Unchecked []string       // Names of folders that can hold more of them.
}

// UnsentDeletions tells what a takeover would pass on to the PCs that are
// invited again. It does not wait for a folder that is unavailable or still
// being scanned, but names it.
func (d *Desktop) UnsentDeletions(id string) (Deletions, error) {
	ws := d.lookup(id)
	if ws == nil {
		return Deletions{}, errSyncStopped
	}
	return ws.unsentDeletions(nil)
}

// KnownProject describes an invitation to a project that is already on this
// PC. Reconnecting shares its existing files with the inviting PC and deletes on
// each side what the other one has deleted. A person confirms that first, unless
// the two are connected already.
type KnownProject struct {
	Name      string
	Inviter   string `json:",omitempty"`
	DeviceID  string
	Current   bool // This PC already follows the inviting device.
	Connected bool // The two share the project right now.
	Recorded  bool // The project's shared records name the inviting device.
	Manages   bool // This PC stays a Manager next to the inviting one.
	SignsIn   bool // The Manager that it replaces was approved to sign in here over SSH.
}

// followsInviter reports whether a registration already belongs to the
// inviting Manager. Older versions identified it by the entry ID alone.
func followsInviter(entry projects.Entry, code connectionCode) bool {
	return entry.HostID == code.DeviceID || (entry.HostID == "" && entry.ID == guestEntryID(code))
}

// InvitedProject returns nil when the invitation is for a project that this PC
// has not joined. An invitation is a connection code or the ID of a received
// direct invitation.
func (d *Desktop) InvitedProject(invitation string) (*KnownProject, error) {
	code, sender, err := d.invitedCode(invitation)
	if err != nil {
		return nil, err
	}
	entry, err := d.joinedProject(code)
	if err != nil || entry == nil {
		return nil, err
	}
	connected := false
	if ws := d.lookup(entry.ID); ws != nil {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		if ws.active != nil {
			state, err := ws.checkInviter(code)
			if err != nil {
				return nil, err
			}
			connected = slices.ContainsFunc(state.Sync.Peers, func(peer Peer) bool { return peer.ID == code.DeviceID && peer.confirmed })
		}
	}
	// The sender chose its own name. Show the one that this project knows the
	// device by first.
	recorded := recordedDeviceName(d.projectManifestDir(*entry), code.DeviceID)
	inviter := cmp.Or(recorded, sender)
	if recorded != "" && sender != "" && sender != recorded {
		inviter += " (" + sender + ")"
	}
	known := &KnownProject{Name: entry.Label(), Inviter: inviter, DeviceID: code.DeviceID, Connected: connected, Recorded: recorded != "", Manages: entry.CanManage()}
	// A PC that took over still names its first Manager. It asks before sharing
	// its files with that one again, and keeps its devices.
	if !known.Manages {
		known.Current = followsInviter(*entry, code)
		known.SignsIn = !known.Current && d.grantsSSH(*entry)
	}
	return known, nil
}

// ReconnectProject asks the inviting Manager to admit the project that is
// already on this PC. Its folders keep syncing with their current peers until
// the request is approved, and after it is declined.
func (d *Desktop) ReconnectProject(invitation, binary string) (string, error) {
	code, _, err := d.invitedCode(invitation)
	if err != nil {
		return "", err
	}
	entry, err := d.joinedProject(code)
	if err != nil {
		return "", err
	}
	if entry == nil {
		return "", errors.New("이 PC에서 프로젝트를 찾을 수 없습니다")
	}
	err = d.reconnectProject(*entry, code, binary)
	if d.nearby != nil && d.nearby.direct.Load() != nil {
		d.nearby.direct.Load().accepted(invitation, err)
	}
	return entry.ID, err
}

func (d *Desktop) reconnectProject(entry projects.Entry, code connectionCode, binary string) error {
	if _, err := d.OpenProject(entry.ID, binary); err != nil {
		return err
	}
	ws := d.lookup(entry.ID)
	if ws == nil {
		return errSyncStopped
	}
	request, err := ws.requestReconnect(code)
	if err != nil {
		return err
	}
	ws.mu.Lock()
	returns := request.registered
	ws.mu.Unlock()
	// A PC that declines or cannot be reached ends this at once. The monitor
	// does the rest, because checking the files can take minutes.
	if !returns && request.poll.TryLock() {
		_, err = ws.askInviter(request)
		request.poll.Unlock()
		if err != nil {
			// The caller shows this failure. The invitation is not declined, so
			// that a person can accept it again.
			ws.mu.Lock()
			if ws.reconnect == request || ws.reconnect == nil {
				ws.reconnect, ws.joinError = nil, ""
			}
			ws.mu.Unlock()
		}
	}
	return err
}

// CancelReconnect withdraws the request or clears the reason it ended.
func (d *Desktop) CancelReconnect(id string) {
	if ws := d.lookup(id); ws != nil {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		ws.endReconnect("")
	}
}

// ConfirmReconnect accepts that items deleted on this PC are deleted on the
// other PCs as well. It takes the number that a person was shown.
func (d *Desktop) ConfirmReconnect(id string, deletions int) {
	if ws := d.lookup(id); ws != nil {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		if ws.reconnect != nil && ws.reconnect.deletions == deletions {
			ws.reconnect.accepted = ws.reconnect.deletedIn
		}
	}
}

func (d *Desktop) invitedCode(invitation string) (connectionCode, string, error) {
	if digest, err := hex.DecodeString(invitation); err != nil || len(digest) != sha256.Size {
		code, err := parseCode(invitation)
		return code, "", err
	}
	_, offer, err := d.receivedInvitation(invitation)
	if err != nil {
		return connectionCode{}, "", err
	}
	code, err := parseCode(offer.code)
	return code, offer.Sender, err
}

// joinedProject finds the registration that an invitation refers to. Older
// versions could register one project twice. The inviting Manager's copy comes
// first, then the one that is in use.
func (d *Desktop) joinedProject(code connectionCode) (*projects.Entry, error) {
	entries, err := d.registry().Projects()
	if err != nil {
		return nil, err
	}
	var joined *projects.Entry
	best := 0
	for i, entry := range entries {
		if entry.Project.ID != code.ProjectID {
			continue
		}
		rank := 1
		if followsInviter(entry, code) || entry.ID == guestEntryID(code) {
			rank = 4
		} else if ws := d.lookup(entry.ID); ws != nil {
			if state, err := ws.Status(); err == nil && state.Entry != nil {
				rank = 2
				if slices.ContainsFunc(state.Sync.Peers, func(peer Peer) bool { return peer.Connected }) {
					rank = 3
				}
			}
		}
		if rank > best {
			joined, best = &entries[i], rank
		}
	}
	return joined, nil
}

// checkInviter refuses another Manager while the current one is connected.
func (app *App) checkInviter(code connectionCode) (DesktopState, error) {
	state, err := app.state()
	if err != nil {
		return DesktopState{}, err
	}
	if state.Entry == nil {
		return DesktopState{}, errSyncStopped
	}
	if state.Sync.DeviceID == code.DeviceID {
		return DesktopState{}, errOwnInvitation
	}
	for _, peer := range state.Sync.Peers {
		if !peer.Manager || !peer.Connected || peer.ID == code.DeviceID {
			continue
		}
		if !peer.confirmed {
			// A busy engine cannot tell whether that Manager only refuses this PC.
			return DesktopState{}, engineError{context.DeadlineExceeded}
		}
		return DesktopState{}, errAlreadyInProject
	}
	return state, nil
}

func (app *App) requestReconnect(code connectionCode) (*pendingReconnect, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	state, err := app.checkInviter(code)
	if err != nil {
		return nil, err
	}
	if app.reconnect == nil || app.reconnect.code.Token != code.Token {
		app.endReconnect("")
		app.reconnect = &pendingReconnect{
			pendingJoin: pendingJoin{code: code, deviceID: state.Sync.DeviceID, name: app.engine.localDeviceName()},
			profile:     projectProfilePath(app.engine.root, state.Entry.Role, state.Entry.ID),
			versions:    make(map[string][]string),
		}
	}
	app.reconnect.look(state.Sync.Peers)
	app.reconnect.retry, app.joinError = time.Time{}, ""
	return app.reconnect, nil
}

// pollReconnect moves a request forward. It asks the inviting Manager, looks
// for deletions and connects. An unreachable PC or a large folder can take a
// while, so the session lock is only held to read and publish the state.
func (d *Desktop) pollReconnect(ws *App) error {
	request, err := ws.nextReconnect()
	if request == nil || !request.poll.TryLock() {
		return err
	}
	defer request.poll.Unlock()
	if approved, err := ws.askInviter(request); !approved {
		return err
	}
	// The inviting PC closes the code an hour after the last request. A folder can
	// be unavailable here, or a person away from the question, for longer than that.
	if listed, err := ws.askFiles(request, 20*time.Minute); !listed {
		return err
	}
	if settled, err := d.settleDeletions(ws, request); !settled {
		return err
	}
	return d.finishReconnect(ws, request)
}

// nextReconnect returns the request if it can move forward now.
func (app *App) nextReconnect() (*pendingReconnect, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.reconnect == nil {
		return nil, nil
	}
	// The current Manager can be back, which ends the request.
	state, err := app.state()
	request := app.reconnect
	if err != nil || request == nil {
		return nil, err
	}
	request.look(state.Sync.Peers)
	if request.connected {
		request.deletions, request.deletedIn = 0, nil // They were passed on already.
	}
	if request.unclear || time.Now().Before(request.retry) {
		return nil, nil
	}
	if request.registered && !request.connected && time.Since(app.managerMissing) < memberReturnDelay {
		return nil, nil
	}
	return request, nil
}

// askInviter reports whether the inviting Manager approved the request.
func (app *App) askInviter(request *pendingReconnect) (bool, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if request.approved {
		return true, nil // The code can expire after the approval.
	}
	var project *projects.Project
	err := app.holdInviter(request)
	if err == nil {
		project, err = request.ask(app)
	}
	if app.reconnect != request {
		request.withdraw()
		return false, nil // Cancelled, replaced or stopped in the meantime.
	}
	request.pending = request.pending || project == nil && err == nil
	if err != nil && request.ended(err) {
		app.reconnect = nil
		if request.connected {
			err = nil // Both PCs share the project without this request.
		}
	}
	request.approved, app.joinError = project != nil && err == nil, ""
	if err != nil {
		app.joinError = err.Error()
	}
	return request.approved, err
}

// askFiles gets the list that unsentDeletions compares with this PC. This comes
// right after the approval, because the inviting PC soon closes the code. The
// request goes on without a list if that one cannot send any. Other PCs can
// bring files there while this one scans its folders or a person thinks about
// the question, so a list that has reached the given age is replaced if
// possible.
func (app *App) askFiles(request *pendingReconnect, age time.Duration) (bool, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	first := request.listed.IsZero()
	if request.connected || !first && (request.files == nil || time.Since(request.listed) < age) {
		return true, nil
	}
	var files map[string][]listedItem
	err := request.exchange(app, func() (err error) {
		files, err = request.requestFiles(nil)
		return err
	})
	if app.reconnect != request {
		return false, nil // Cancelled, replaced or stopped in the meantime.
	}
	if err != nil && first && !request.ended(err) {
		app.joinError = err.Error()
		return false, err
	}
	if files != nil {
		request.files = files
	}
	request.listed, app.joinError = time.Now(), ""
	return true, nil
}

// requestFiles proves with the certificate of the engine that this is the approved
// device.
func (request *pendingReconnect) requestFiles(items map[string][]string) (map[string][]listedItem, error) {
	identity, err := tls.LoadX509KeyPair(filepath.Join(request.profile, "cert.pem"), filepath.Join(request.profile, "key.pem"))
	if err != nil {
		return nil, err
	}
	return request.code.requestFiles(identity, items)
}

// holdInviter pauses an inviting PC that is still a device here before it gets
// the request. It would connect as soon as a person approves the request there,
// before the deletions on this PC are settled. A request that ends without them
// leaves the device paused, because the approval can still follow. Unlike a
// removal, a pause keeps the list of its files for unsentDeletions. A PC that
// cannot be reached stays as it is, because it connects on its own once it is
// back.
func (app *App) holdInviter(request *pendingReconnect) error {
	if !request.registered || request.connected {
		return nil
	}
	if err := request.exchange(app, request.code.reach); err != nil {
		return err
	}
	if app.reconnect != request {
		return errAdmissionClosed // Withdrawn before the other PC got it.
	}
	peers, err := app.engine.connectedPeers()
	if err != nil {
		return err
	}
	if len(peers) == 0 {
		return errSyncExited // The inviting PC was listed before.
	}
	request.look(peers)
	if !request.registered || request.connected {
		return nil
	}
	if err := app.engine.pause(request.code.DeviceID); err != nil {
		return err
	}
	request.registered = false
	return nil
}

// settleDeletions reports whether the PCs can connect without deleting items
// that nobody was asked about. A PC that was left behind can have been cleaned
// up, and the other PCs would lose the same files.
func (d *Desktop) settleDeletions(ws *App, request *pendingReconnect) (bool, error) {
	ws.mu.Lock()
	connected, unanswered := request.connected, request.needsAnswer()
	ws.mu.Unlock()
	if connected {
		return true, nil // The deletions were passed on already.
	}
	if unanswered {
		return false, nil // The answer starts the next check.
	}
	// Approving an SSH key can hold this lock for minutes. The result would be
	// outdated by the time finishReconnect gets it.
	if !d.remoteSetupMu.TryLock() {
		return false, nil
	}
	d.remoteSetupMu.Unlock()
	var deletions Deletions
	err := ws.engine.scanFolders()
	if err == nil {
		_, err = ws.askFiles(request, time.Minute)
	}
	if err == nil {
		deletions, err = ws.unsentDeletions(request)
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.reconnect != request {
		return false, nil
	}
	if err != nil {
		ws.joinError, request.retry = err.Error(), time.Now().Add(reconnectRetryDelay)
		return false, err
	}
	ws.joinError, request.deletions, request.deletedIn = "", deletions.Count, deletions.Folders
	request.complete = false // This question can be about more deletions than the one before.
	return !request.needsAnswer(), nil
}

// finishReconnect connects the project to the Manager that approved it.
func (d *Desktop) finishReconnect(ws *App, request *pendingReconnect) error {
	if !d.remoteSetupMu.TryLock() {
		return nil // Try again on the next refresh instead of waiting.
	}
	defer d.remoteSetupMu.Unlock()
	defer d.holdRunDecisions()()
	ws.mu.Lock()
	defer ws.mu.Unlock()
	// The current Manager can have connected since the last status update. That
	// ends the request, or delays it until a busy engine confirms it.
	_, err := ws.checkInviter(request.code)
	if ws.reconnect != request || engineBusy(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := d.adoptManager(ws, request.code); err != nil {
		ws.joinError, request.retry = err.Error(), time.Now().Add(reconnectRetryDelay)
		return err
	}
	ws.reconnect, ws.joinError = nil, ""
	return nil
}

// adoptManager connects a project to the Manager that approved it. The caller
// holds remoteSetupMu, the decisions about commands and ws.mu.
func (d *Desktop) adoptManager(ws *App, code connectionCode) error {
	address := net.JoinHostPort(code.Host, strconv.Itoa(code.SyncPort))
	if ws.active.CanManage() {
		return ws.engine.pair(code.DeviceID, address)
	}
	peers, err := ws.engine.connectedPeers()
	if err != nil {
		return err
	}
	// A guest cannot revoke devices, and its new Manager can only revoke them
	// on its own PC. End the previous Manager's access here.
	previous := slices.DeleteFunc(peers, func(peer Peer) bool { return peer.ID == code.DeviceID })
	for _, peer := range previous {
		if err := errors.Join(d.withdrawRuns(*ws.active, peer.ID), d.withdrawSSH(*ws.active, peer.ID)); err != nil {
			return err
		}
	}
	if err := ws.engine.follow(code.DeviceID, address); err != nil {
		return err
	}
	entry := *ws.active
	entry.HostID = code.DeviceID
	if err := ws.store.Save(entry); err != nil {
		return err
	}
	ws.active, ws.managerChecked = &entry, time.Time{}
	for _, peer := range previous {
		if err := ws.closeViewer(peer.ID); err != nil {
			log.Printf("closing the previous Manager's screen: %v", err)
		}
	}
	return nil
}

// folderRequests calls use for every folder of the running project and tells
// why a folder is unavailable. It does not hold the engine lock, so that the
// project can stop meanwhile.
func (engine *syncEngine) folderRequests(use func(session *syncSession, folder projects.Folder, unavailable string) error) error {
	engine.mu.Lock()
	session := engine.active
	if session == nil {
		engine.mu.Unlock()
		return errSyncStopped
	}
	folders, unavailable := session.project.Folders, session.unavailable
	engine.mu.Unlock()
	for _, folder := range folders {
		if err := use(session, folder, unavailable[folder.ID]); err != nil {
			log.Printf("checking folder %s before reconnecting: %v", folder.ID, err)
			return errProjectFolder
		}
	}
	return nil
}

// scanFolders returns once Syncthing knows every local change. Those in an
// unavailable folder stay unknown.
func (engine *syncEngine) scanFolders() error {
	return engine.folderRequests(func(session *syncSession, folder projects.Folder, unavailable string) error {
		if unavailable != "" {
			return errors.New(unavailable)
		}
		if session.replaced(folder) {
			return errFolderPaused
		}
		return session.withScans(context.Background(), func() error {
			return session.request(scanLimit, http.MethodPost, "db/scan?folder="+folder.ID, nil, nil)
		})
	})
}

// unsentDeletions counts the items that were deleted here and that the inviting
// PC still has. A connection would delete them there too. A third PC can have
// items that only the previous Manager passed on, so the deletions that this
// Manager missed count as well. Without its list nothing does: an attempt that
// never led to a connection must not raise questions about old deletions. A PC
// that was a Manager itself leaves out its guests, because they often missed
// what everybody else knows. The number is an estimate if the inviting PC sent
// no list of its files, and for a takeover, which has no request.
func (app *App) unsentDeletions(request *pendingReconnect) (Deletions, error) {
	app.mu.Lock()
	if app.active == nil {
		app.mu.Unlock()
		return Deletions{}, errSyncStopped
	}
	managed := app.active.CanManage()
	peers, err := app.engine.connectedPeers()
	app.mu.Unlock()
	if err != nil {
		return Deletions{}, err
	}
	result := Deletions{Folders: make(map[string]int)}
	var inviter string
	var files map[string][]listedItem
	if request != nil {
		inviter, files = request.code.DeviceID, request.files
	}
	previous := slices.DeleteFunc(slices.Clone(peers), func(peer Peer) bool { return managed || peer.ID == inviter })
	err = app.engine.folderRequests(func(session *syncSession, folder projects.Folder, unavailable string) error {
		if unavailable != "" && request != nil {
			return errors.New(unavailable) // Its deletions would follow once it is back.
		}
		if unavailable != "" {
			result.Unchecked = append(result.Unchecked, folder.Name)
			return nil
		}
		var count, missed int
		var err error
		scanned := true
		if theirs, shared := files[folder.ID]; files == nil || theirs == nil && shared {
			count, scanned, err = session.estimateDeletions(folder.ID, peers, inviter)
		} else if count, err = request.deletedHere(session, folder, theirs); err == nil {
			missed, _, err = session.missedDeletions(folder.ID, previous)
		}
		if count = max(count, missed); count > 0 {
			result.Count += count
			result.Folders[folder.ID] = count
		}
		if !scanned {
			result.Unchecked = append(result.Unchecked, folder.Name)
		}
		return err
	})
	return result, err
}

// lacksDeletions reports whether a device left without some deletions in these
// folders, for example because one of them was unavailable there. A warning can
// be needless, but never missing, so it counts as well if the engine cannot tell.
func (engine *syncEngine) lacksDeletions(peer Peer, folders map[string]int) bool {
	engine.mu.Lock()
	session := engine.active
	engine.mu.Unlock()
	if session == nil {
		return true
	}
	for folder := range folders {
		count, listed, err := session.missedDeletions(folder, []Peer{peer})
		if err != nil || count > 0 || len(listed) == 0 {
			return true
		}
	}
	return false
}

// missedDeletions compares with the list of files that each device had when it
// was last connected. Nothing tells which list is the latest, so the highest
// number counts.
func (session *syncSession) missedDeletions(folderID string, peers []Peer) (count int, listed []string, err error) {
	for _, peer := range peers {
		var completion struct {
			NeedDeletes int
			Sequence    int64
		}
		if err := session.load("db/completion?folder="+folderID+"&device="+peer.ID, &completion); err != nil {
			return 0, nil, err
		}
		count = max(count, completion.NeedDeletes)
		if completion.Sequence > 0 {
			listed = append(listed, peer.ID)
		}
	}
	return count, listed, nil
}

// estimateDeletions uses the lists of all devices. If the engine has none of
// the inviting PC, or none at all before a takeover, every deletion that it
// remembers counts: a question can be needless, but never missing. The engine
// misses recent deletions in a folder that is still being scanned or not being
// watched.
func (session *syncSession) estimateDeletions(folderID string, peers []Peer, inviter string) (count int, scanned bool, err error) {
	status, err := session.rememberedDeletions(folderID)
	if err != nil {
		return 0, false, err
	}
	count, listed, err := session.missedDeletions(folderID, peers)
	if len(listed) == 0 || inviter != "" && !slices.Contains(listed, inviter) {
		count = max(count, status.LocalDeleted)
	}
	state := status.state()
	return count, (state == "idle" || state == "syncing") && status.WatchError == "", err
}

// folderDeletions is what the engine tells about a folder.
type folderDeletions struct {
	engineFolder
	LocalDeleted int // Every deletion that it remembers.
}

// rememberedDeletions fails for a folder that the engine has stopped, because it
// counts nothing in there. Its drive can be unplugged while others are compared.
func (session *syncSession) rememberedDeletions(folderID string) (status folderDeletions, err error) {
	if err = session.load("db/status?folder="+folderID, &status); err == nil && status.State == "" {
		err = errFolderPaused
	}
	return status, err
}

// listedItem is a file or directory that a project still has according to the
// engine.
type listedItem struct {
	Name     string
	Children []listedItem `json:",omitempty"`
	Version  []string     `json:",omitempty"` // The last change by each device, like "ABCDEFG:1700000000".
}

// deletedHere counts the items of the inviting PC that this one could delete
// there. The other missing ones are new to this PC, or the inviting PC has a
// version that includes the deletion, usually because it created them again.
func (request *pendingReconnect) deletedHere(session *syncSession, folder projects.Folder, theirs []listedItem) (int, error) {
	deletions, err := session.deletions(folder, theirs)
	if err != nil {
		return 0, err
	}
	for names := range slices.Chunk(slices.Sorted(maps.Keys(deletions)), 1000) {
		items, err := request.requestFiles(map[string][]string{folder.ID: names})
		if err != nil {
			log.Printf("comparing deletions in folder %s with the inviting PC: %v", folder.ID, err)
			break // Its last answers are better than none.
		}
		for _, item := range items[folder.ID] {
			request.versions[folder.ID+"/"+item.Name] = item.Version
		}
	}
	maps.DeleteFunc(deletions, func(name string, deletion []string) bool {
		return includes(request.versions[folder.ID+"/"+name], deletion)
	})
	return len(deletions), nil
}

// includes reports whether a version of an item was made with the knowledge of
// an earlier one or of a deletion. It then replaces that one. Of two versions
// that do not include each other, either can win.
func includes(version, earlier []string) bool {
	known := make(map[string]uint64)
	for _, change := range version {
		device, number, _ := strings.Cut(change, ":")
		counter, err := strconv.ParseUint(number, 10, 64)
		if device == "" || err != nil {
			return false
		}
		known[device] = counter
	}
	return len(earlier) != 0 && !slices.ContainsFunc(earlier, func(change string) bool {
		device, number, _ := strings.Cut(change, ":")
		last, err := strconv.ParseUint(number, 10, 64)
		counter, found := known[device]
		return err != nil || !found || last > counter
	})
}

// versions looks up which versions of some items this PC itself has. A newer
// one can belong to a PC that never returns. An item has no version if one that
// does not include it is about to replace it. Those after an error are missing.
func (session *syncSession) versions(folderID string, names []string) (items []listedItem, err error) {
	for _, name := range names {
		var index struct{ Local, Global struct{ Version []string } }
		if err := session.load(indexQuery(folderID, name), &index); err != nil {
			return items, err
		}
		item := listedItem{Name: name}
		if includes(index.Global.Version, index.Local.Version) {
			item.Version = index.Local.Version
		}
		items = append(items, item)
	}
	return items, nil
}

func indexQuery(folderID, name string) string {
	return "db/file?" + url.Values{"folder": {folderID}, "file": {name}}.Encode()
}

// deletions returns the items of another PC that were deleted here, each with
// the version of its deletion.
func (session *syncSession) deletions(folder projects.Folder, theirs []listedItem) (map[string][]string, error) {
	status, err := session.rememberedDeletions(folder.ID)
	if err != nil {
		return nil, err
	}
	deletions := make(map[string][]string)
	var compare func(directory string, theirs []listedItem, present bool) error
	compare = func(directory string, theirs []listedItem, present bool) error {
		here := make(map[string]bool) // Whether an item is a directory. A link to one is not.
		if present {
			// The engine knows about anything that cannot be read.
			entries, _ := os.ReadDir(filepath.Join(folder.Path, filepath.FromSlash(directory)))
			for _, entry := range entries {
				here[entry.Name()] = entry.IsDir()
			}
		}
		for _, item := range theirs {
			if len(deletions) == status.LocalDeleted {
				return nil // The engine remembers no more.
			}
			name := path.Join(directory, item.Name)
			isDirectory, exists := here[item.Name]
			if !exists {
				var index struct {
					Local struct {
						Deleted, Invalid bool
						Version          []string
					}
				}
				if err := session.load(indexQuery(folder.ID, name), &index); err != nil && !errors.Is(err, engineStatus(http.StatusNotFound)) {
					return err
				}
				if index.Local.Deleted && !index.Local.Invalid {
					deletions[name] = index.Local.Version
				}
			}
			if len(item.Children) != 0 {
				if err := compare(name, item.Children, isDirectory); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return deletions, compare("", theirs, true)
}

// beginRegistration prepares a guest profile that this PC may have used before.
// Its earlier registration can still list devices, some of them admitted here
// while this PC was a Manager.
func (engine *syncEngine) beginRegistration(managerID string) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil {
		return errSyncStopped
	}
	var devices []struct{ DeviceID string }
	if err := session.load("config/devices", &devices); err != nil {
		return err
	}
	for _, device := range devices {
		if device.DeviceID == session.deviceID || device.DeviceID == managerID {
			continue
		}
		if err := session.api(http.MethodDelete, "config/devices/"+device.DeviceID, nil, nil); err != nil {
			return err
		}
	}
	if err := session.inheritTaskWriter(engine.root); err != nil {
		log.Printf("keeping this PC's task identity: %v", err)
	}
	return forgetRunDecisions(filepath.Dir(session.manifestDir))
}

// inheritTaskWriter keeps the tasks and worker offers of a PC that returns to
// a project through another Manager. Its new profile would otherwise count as
// another installation, which cannot update them.
func (session *syncSession) inheritTaskWriter(root string) error {
	writer, err := manifest.LocalWriterID(session.manifestDir)
	if err != nil || writer != "" {
		return err
	}
	profiles, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var newest time.Time
	for _, dir := range profiles {
		profile := filepath.Join(root, dir.Name())
		info, err := os.Stat(filepath.Join(profile, "task-writer.json"))
		if err != nil || !info.ModTime().After(newest) {
			continue
		}
		config, err := readProfileConfig(profile)
		if err != nil || !slices.ContainsFunc(config.Folders, func(f profileFolder) bool { return f.ID == session.projectID+"-manifest" }) {
			continue
		}
		if previous, err := manifest.LocalWriterID(filepath.Join(profile, "manifest")); err == nil && previous != "" {
			writer, newest = previous, info.ModTime()
		}
	}
	if writer == "" {
		return nil
	}
	return atomicfile.WriteJSON(filepath.Join(filepath.Dir(session.manifestDir), "task-writer.json"), writer)
}
