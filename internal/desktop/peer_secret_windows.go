package desktop

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
	"unsafe"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/sys/windows"
)

type secretPeer struct {
	self, profile, nearbyID, address, name string
	project, folder, computer              string // Names for people. computer is empty unless the member chose another name.
	sharedName                             bool   // People could take another member for this one.
	entry, path                            string // This PC's registration and its copy of the folder.
	session                                *syncSession
}

// secretPeer finds a member that is connected directly now.
func (d *Desktop) secretPeer(entry, folder, id string) (secretPeer, bool) {
	app, peers, err := d.lockDirectMembers(entry, folder)
	if err != nil {
		return secretPeer{}, false
	}
	defer app.mu.Unlock()
	return app.directPeer(entry, folder, id, peers)
}

// lockDirectMembers is lockDirectProject for a PC that is busy. The engine runs
// below other programs there and would answer too late. One late answer must not
// look like a member who has left, because that would discard what a person has
// just allowed.
func (d *Desktop) lockDirectMembers(entry, folder string) (app *App, peers []Peer, err error) {
	if app := d.lookup(entry); app != nil {
		app.engine.mu.Lock()
		session := app.engine.active
		app.engine.mu.Unlock()
		if session != nil {
			defer d.borrowed.hurry(session)()
		}
	}
	for range 3 {
		app, peers, err = d.lockDirectProject(entry, folder)
		if err == nil || errors.Is(err, errPeerDesktopOffline) {
			break
		}
	}
	return app, peers, err
}

// directPeer picks one of the members of the project. The caller holds app.mu.
func (app *App) directPeer(entry, folder, id string, peers []Peer) (secretPeer, bool) {
	app.engine.mu.Lock()
	defer app.engine.mu.Unlock()
	s := app.engine.active
	if s != nil && s.projectID == entry[:32] {
		for _, p := range peers {
			if p.ID == id && p.DirectLAN && p.NearbyID != "" && p.connectedIP != "" {
				name, computer := memberName(p), p.Name
				if computer == name {
					computer = ""
				}
				same := slices.ContainsFunc(peers, func(other Peer) bool { return other.ID != id && sameName(p, other) })
				shared, _ := app.active.Project.FolderByID(folder)
				if used, ok := s.project.FolderByID(folder); ok {
					shared.Path = used.Path // The engine resolves links.
				}
				return secretPeer{
					self: s.deviceID, profile: filepath.Dir(s.manifestDir), nearbyID: p.NearbyID, address: p.connectedIP, name: name,
					project: app.active.Label(), folder: shared.Name, computer: computer, sharedName: same,
					entry: entry, path: shared.Path, session: s,
				}, true
			}
		}
	}
	return secretPeer{}, false
}

// sameName tells whether people could take one member for the other.
func sameName(a, b Peer) bool {
	for _, name := range []string{a.DisplayName, a.Name} {
		if name = foldName(name); name != "" && (name == foldName(b.DisplayName) || name == foldName(b.Name)) {
			return true
		}
	}
	return false
}

func memberName(p Peer) string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Name
}

func (d *Desktop) inboundSecret(o secretOffer, nearby string) (secretPeer, bool) {
	return d.inboundPeer(runOffer{o.Project, o.Folder, o.From, o.To}, nearby)
}

// inboundPeer finds the member that sent an offer. Both project keys sign the
// offer, so its connection can use another address than the synchronization.
func (d *Desktop) inboundPeer(o runOffer, nearby string) (secretPeer, bool) {
	d.mu.Lock()
	var entries []string
	for id := range d.sessions {
		if projects.ValidEntryID(id) && id[:32] == o.Project {
			entries = append(entries, id)
		}
	}
	d.mu.Unlock()
	for _, id := range entries {
		p, ok := d.secretPeer(id, o.Folder, o.From)
		if ok && p.self == o.To && p.nearbyID == nearby {
			return p, true
		}
	}
	return secretPeer{}, false
}

const windowsYes = 6 // IDYES from WinUser.h

// MessageBoxW calls this export without a time limit.
var messageBoxTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxTimeoutW")

func (d *Desktop) confirmSecret(o secretOffer, peer secretPeer, sending bool) bool {
	labels, closes := d.labels().secret, time.Now().Add(consentTime)
	body, err := windows.UTF16PtrFromString(labels.message(o, peer, sending, closes))
	if err != nil || messageBoxTimeout.Find() != nil {
		return false
	}
	title, _ := windows.UTF16PtrFromString(labels.title)
	choice, _, _ := messageBoxTimeout.Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)),
		windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND, 0, uintptr(consentTime.Milliseconds()))
	return choice == windowsYes && time.Now().Before(closes)
}

func (labels secretLabels) message(o secretOffer, peer secretPeer, sending bool, closes time.Time) string {
	action, id := labels.receive, o.From
	if sending {
		action, id = labels.send, o.To
	}
	return fmt.Sprintf("%s\n\n%s: %s\n%s: %q\n%s: %q\n%s: %q\n\n%s: %s\n%s: %s\n\n", action,
		labels.variable, o.Name, labels.project, peer.project, labels.folder, peer.folder, labels.device, peer.name,
		labels.deviceID, id, labels.folderID, o.Folder) + fmt.Sprintf(labels.consent, closes.Format(time.TimeOnly))
}

func (d *Desktop) agentSendSecret(w http.ResponseWriter, r *http.Request) {
	id, folder := r.PathValue("id"), r.PathValue("folder")
	if folder != "" {
		if _, ok := d.taskWorkspace(w, r); !ok {
			return
		}
	} else if _, ok := d.agentProjectEntry(w, id); !ok {
		return
	}
	var in agentapi.PeerSecret
	if !decodeAgentBody(w, r, 1024, &in) || !secretName.MatchString(in.Name) || !deviceIDPattern.MatchString(in.DeviceID) ||
		(folder != "" && in.FolderID != "" && in.FolderID != folder) {
		writeAgentError(w, http.StatusBadRequest, "invalid_arguments")
		return
	}
	if folder == "" {
		folder = in.FolderID
	}
	if !projects.ValidEntryID(id) || !projects.ValidFolderID(id[:32], folder) {
		writeAgentError(w, http.StatusBadRequest, "invalid_arguments")
		return
	}
	inbox := d.nearby.direct.Load() // Its certificate proves which PC sends.
	if inbox == nil {
		writeAgentError(w, http.StatusConflict, "secret_inbox_unavailable")
		return
	}
	if !d.secretMu.TryLock() {
		writeAgentError(w, http.StatusConflict, "secret_transfer_unavailable")
		return
	}
	defer d.secretMu.Unlock()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(4 * time.Minute))
	peer, ok := d.secretPeer(id, folder, in.DeviceID)
	o := secretOffer{id[:32], folder, peer.self, in.DeviceID, in.Name}
	if !ok || !o.valid() {
		writeAgentError(w, http.StatusConflict, errSecretPeer.Error())
		return
	}
	if !d.confirmSecret(o, peer, true) || r.Context().Err() != nil {
		writeAgentError(w, http.StatusConflict, "secret_transfer_cancelled")
		return
	}
	stillConnected := func() bool {
		current, ok := d.secretPeer(id, folder, in.DeviceID)
		return ok && current == peer && r.Context().Err() == nil
	}
	if !stillConnected() {
		writeAgentError(w, http.StatusConflict, errSecretPeerChanged.Error())
		return
	}
	endpoint := net.JoinHostPort(peer.address, strconv.Itoa(directInvitePort))
	conn, err := dialDirectInbox(endpoint, peer.nearbyID, inbox.cert)
	if err != nil {
		writeAgentError(w, http.StatusConflict, errSecretPeer.Error())
		return
	}
	defer conn.Close()
	if err := deliverSecret(r.Context(), conn, peer.profile, o, func() ([]byte, error) {
		if !stillConnected() {
			return nil, errSecretPeerChanged
		}
		return []byte(os.Getenv(in.Name)), nil
	}); err != nil {
		writeAgentError(w, http.StatusConflict, err.Error())
		return
	}
	writeAgentJSON(w, http.StatusOK, agentapi.SecretReceipt{Status: "stored"})
}

func (d *Desktop) registerSecretInbox(mux *http.ServeMux) {
	secretInbox{d.inboundSecret, d.acceptSecret, d.storeSecret}.register(mux)
}

func (d *Desktop) acceptSecret(o secretOffer, p secretPeer) int {
	if !d.secretMu.TryLock() {
		return http.StatusServiceUnavailable
	}
	defer d.secretMu.Unlock()
	if !d.confirmSecret(o, p, false) {
		return http.StatusForbidden
	}
	path, err := d.secretPath(o)
	if err != nil {
		return http.StatusInternalServerError
	}
	if _, err := os.Lstat(path); err == nil {
		return http.StatusConflict // Say so before the value leaves the other PC.
	}
	return http.StatusOK
}
