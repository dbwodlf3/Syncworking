package desktop

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/sys/windows"
)

type secretPeer struct {
	self, profile, nearbyID, address, name string
}

func (d *Desktop) secretPeer(entry, folder, id string) (secretPeer, bool) {
	app, peers, err := d.lockDirectProject(entry, folder)
	if err != nil {
		return secretPeer{}, false
	}
	defer app.mu.Unlock()
	app.engine.mu.Lock()
	defer app.engine.mu.Unlock()
	s := app.engine.active
	if s != nil && s.projectID == entry[:32] {
		for _, p := range peers {
			if p.ID == id && p.DirectLAN && p.NearbyID != "" && p.connectedIP != "" {
				name := p.DisplayName
				if name == "" {
					name = p.Name
				}
				return secretPeer{s.deviceID, filepath.Dir(s.manifestDir), p.NearbyID, p.connectedIP, name}, true
			}
		}
	}
	return secretPeer{}, false
}

func (d *Desktop) inboundSecret(o secretOffer, nearby, ip string) (secretPeer, bool) {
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
		if ok && p.self == o.To && p.nearbyID == nearby && p.address == ip {
			return p, true
		}
	}
	return secretPeer{}, false
}

const windowsYes = 6 // IDYES from WinUser.h

func confirmSecret(o secretOffer, peer secretPeer, sending bool) bool {
	action, id := "받아서 이 Windows 계정으로 암호화해 저장할까요?", o.From
	if sending {
		action, id = "이 PC의 환경변수 값을 상대 PC에 보낼까요? 상대 사용자가 값을 읽을 수 있습니다.", o.To
	}
	message := fmt.Sprintf("%s\n\n변수: %s\n상대 PC: %q\n기기 ID: %s\n폴더 ID: %s\n\n직접 요청한 전송만 승인하세요. (90초 이내)", action, o.Name, peer.name, id, o.Folder)
	body, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return false
	}
	title, _ := windows.UTF16PtrFromString("SyncWorking · 비밀값 전송")
	start := time.Now()
	choice, err := windows.MessageBox(0, body, title, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	return err == nil && choice == windowsYes && time.Since(start) < consentTime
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
	if !d.supportsPeerSecrets() || !d.secretMu.TryLock() {
		writeAgentError(w, http.StatusConflict, "secret_transfer_unavailable")
		return
	}
	defer d.secretMu.Unlock()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(4 * time.Minute))
	peer, ok := d.secretPeer(id, folder, in.DeviceID)
	o := secretOffer{id[:32], folder, peer.self, in.DeviceID, in.Name}
	if !ok || !o.valid() {
		writeAgentError(w, http.StatusConflict, "direct_peer_unavailable")
		return
	}
	if !confirmSecret(o, peer, true) || r.Context().Err() != nil {
		writeAgentError(w, http.StatusConflict, "secret_transfer_cancelled")
		return
	}
	stillConnected := func() bool {
		current, ok := d.secretPeer(id, folder, in.DeviceID)
		return ok && current == peer && r.Context().Err() == nil
	}
	if !stillConnected() {
		writeAgentError(w, http.StatusConflict, "direct_peer_changed")
		return
	}
	endpoint := net.JoinHostPort(peer.address, strconv.Itoa(directInvitePort))
	conn, err := dialDirectInbox(endpoint, peer.nearbyID, d.nearby.direct.cert)
	if err != nil {
		writeAgentError(w, http.StatusConflict, "direct_peer_unavailable")
		return
	}
	defer conn.Close()
	failure := "secret_delivery_unconfirmed"
	delivered := deliverSecret(r.Context(), conn, peer.profile, o, func() []byte {
		if !stillConnected() {
			failure = "direct_peer_changed"
			return nil
		}
		value := []byte(os.Getenv(in.Name))
		if !validSecret(value) {
			failure = "missing_or_invalid_environment_value"
		}
		return value
	})
	if !delivered {
		writeAgentError(w, http.StatusConflict, failure)
		return
	}
	writeAgentJSON(w, http.StatusOK, agentapi.SecretReceipt{Status: "stored"})
}

func (d *Desktop) registerSecretInbox(mux *http.ServeMux) {
	box := secretInbox{d.inboundSecret, func(o secretOffer, p secretPeer) bool {
		if !d.secretMu.TryLock() {
			return false
		}
		defer d.secretMu.Unlock()
		return confirmSecret(o, p, false)
	}, d.storeSecret}
	box.register(mux)
}
