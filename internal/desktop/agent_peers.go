package desktop

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

func (d *Desktop) registerPeerAPI(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/projects/{id}/ssh/check", d.agentCheckPeerSSH)
	if d.supportsPeerSecrets() {
		mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/secrets/send_peer_secret", d.agentSendSecret)
		mux.HandleFunc("POST /api/v1/projects/{id}/secrets/send", d.agentSendSecret)
	}
	if d.supportsPeerSSH() {
		mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/ssh/request_peer_ssh", d.agentRequestPeerSSH)
		mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/ssh/get_peer_git_status", d.agentPeerGitStatus)
		mux.HandleFunc("POST /api/v1/projects/{id}/ssh/request", d.agentRequestPeerSSH)
		mux.HandleFunc("POST /api/v1/projects/{id}/ssh/git-status", d.agentPeerGitStatus)
	}
	if d.supportsPeerSSH() || d.peerViewer != nil {
		mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/ssh/check_peer_ssh", d.agentCheckPeerSSH)
		mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/desktop/list_peer_desktops", d.agentFolderDesktopPeers)
	}
	if d.peerViewer != nil {
		mux.HandleFunc("POST /api/v1/projects/{id}/folders/{folder}/desktop/open_peer_desktop", d.agentFolderDesktop)
		mux.HandleFunc("POST /api/v1/projects/{id}/desktop/open", projectCommandContext(d, http.StatusOK, d.agentOpenPeerDesktop))
	}
}

func (d *Desktop) agentOpenPeerDesktop(ctx context.Context, id string, in agentapi.PeerDesktop) (any, error) {
	if !deviceIDPattern.MatchString(in.DeviceID) {
		return nil, fmt.Errorf("%w: use a device ID from get_project", errProjectArgument)
	}
	if (in.MinResources != nil && in.ReadyFolderID == "") || !in.MinResources.Valid() {
		return nil, fmt.Errorf("%w: provide ready_folder_id and valid resource minimums", errProjectArgument)
	}
	return d.launchPeerDesktop(ctx, id, in.ReadyFolderID, in, "stream")
}

func (d *Desktop) agentCheckPeerSSH(w http.ResponseWriter, r *http.Request) {
	d.agentSSHAction(w, r, "check")
}

func (d *Desktop) agentRequestPeerSSH(w http.ResponseWriter, r *http.Request) {
	d.agentSSHAction(w, r, "request")
}

func (d *Desktop) agentPeerGitStatus(w http.ResponseWriter, r *http.Request) {
	d.agentSSHAction(w, r, "git")
}

func (d *Desktop) agentSSHAction(w http.ResponseWriter, r *http.Request, action string) {
	id, folder := r.PathValue("id"), r.PathValue("folder")
	if folder != "" {
		if _, ok := d.taskWorkspace(w, r); !ok {
			return
		}
	} else if _, ok := d.agentProjectEntry(w, id); !ok {
		return
	}
	var in agentapi.PeerGitStatus
	if !decodeAgentBody(w, r, 4096, &in) || !deviceIDPattern.MatchString(in.DeviceID) ||
		(in.FolderID != "" && (action != "git" || folder != "" && folder != in.FolderID)) {
		writeAgentError(w, http.StatusBadRequest, "invalid_arguments")
		return
	}
	var result any
	var err error
	switch action {
	case "git":
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(35 * time.Second))
		if folder == "" {
			folder = in.FolderID
		}
		result, err = d.peerGitStatus(r.Context(), id, folder, in.DeviceID)
	case "request":
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
		err = d.requestPeerSSH(id, folder, in.DeviceID, "", false)
		result = map[string]string{"status": "requested"}
	default:
		result, err = d.checkPeerSSH(r.Context(), id, folder, in.DeviceID)
	}
	if err != nil {
		writeAgentJSON(w, http.StatusConflict, map[string]string{"error": "project_operation_rejected", "message": err.Error()})
		return
	}
	writeAgentJSON(w, http.StatusOK, result)
}

func (d *Desktop) agentFolderDesktopPeers(w http.ResponseWriter, r *http.Request) {
	ws, ok := d.taskWorkspace(w, r)
	if !ok {
		return
	}
	app, peers, err := d.lockDirectProject(ws.entry.ID, ws.folder.ID)
	if err != nil {
		writeAgentJSON(w, http.StatusConflict, map[string]string{"error": "project_operation_rejected", "message": err.Error()})
		return
	}
	app.mu.Unlock()
	list := agentapi.DesktopPeers{Peers: []agentapi.DesktopPeer{}}
	for _, peer := range peers {
		if peer.DirectLAN {
			name := peer.DisplayName
			if name == "" {
				name = peer.Name
			}
			list.Peers = append(list.Peers, agentapi.DesktopPeer{DeviceID: peer.ID, Name: name})
		}
	}
	writeAgentJSON(w, http.StatusOK, list)
}

func (d *Desktop) agentFolderDesktop(w http.ResponseWriter, r *http.Request) {
	ws, ok := d.taskWorkspace(w, r)
	if !ok {
		return
	}
	var in agentapi.FolderPeerDesktop
	if !decodeAgentBody(w, r, 4096, &in) || !deviceIDPattern.MatchString(in.DeviceID) || !in.MinResources.Valid() {
		writeAgentError(w, http.StatusBadRequest, "invalid_arguments")
		return
	}
	target := agentapi.PeerDesktop{DeviceID: in.DeviceID, MinResources: in.MinResources}
	if in.IfReady || in.MinResources != nil {
		target.ReadyFolderID = ws.folder.ID
	}
	window, err := d.launchPeerDesktop(r.Context(), ws.entry.ID, ws.folder.ID, target, "paired-stream")
	if err != nil {
		writeAgentJSON(w, http.StatusConflict, map[string]string{"error": "project_operation_rejected", "message": err.Error()})
		return
	}
	writeAgentJSON(w, http.StatusOK, window)
}
