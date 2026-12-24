package desktop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func (d *Desktop) registerProjectAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/projects/{id}", d.agentProjectInfo)
	mux.HandleFunc("GET /api/v1/projects/{id}/activity", d.agentActivity)
	mux.HandleFunc("GET /api/v1/projects/{id}/activity/history", d.agentFileHistory)
	mux.HandleFunc("GET /api/v1/projects/{id}/activity/version", d.agentActivityVersion)
	mux.HandleFunc("POST /api/v1/projects/{id}/activity/compare", d.agentActivityDiff)
	mux.HandleFunc("GET /api/v1/projects/{id}/handoffs", d.agentProjectHandoffs)
	const questions = "POST /api/v1/projects/{id}/task-questions/"
	mux.HandleFunc(questions+"list_task_questions", questionEndpoint(d, d.pageTaskQuestions))

	mux.HandleFunc(questions+"ask_task", questionEndpoint(d, d.askTask))
	mux.HandleFunc(questions+"answer_task_question", d.agentAnswerTaskQuestion)
	mux.HandleFunc("POST /api/v1/projects/{id}/tasks/complete", projectCommand(d, http.StatusOK, func(id string, in agentapi.CompleteLocalTask) (any, error) {
		return d.CompleteProjectTask(id, in.TaskID, in.Revision, in.Note)
	}))

	// A supervised guest can coordinate work on its own reports. Its
	// supervisor owns enrollment, project setup and the sync engine.
	if d.supervisedGuest != nil {
		return
	}
	d.registerPeerAPI(mux)
	if d.openWindow != nil {
		mux.HandleFunc("POST /api/v1/window/show", projectCommand(d, http.StatusOK, func(_ string, in agentapi.ShowWindow) (any, error) {
			if in.Login {
				d.resumeAtLogin()
				return struct{}{}, nil
			}
			return struct{}{}, d.openWindow(in.Setup)
		}))
	}
	mux.HandleFunc("GET /api/v1/nearby", d.agentNearby)
	mux.HandleFunc("POST /api/v1/spaces", projectCommand(d, http.StatusCreated, d.agentCreateSpace))
	mux.HandleFunc("POST /api/v1/projects", projectCommand(d, http.StatusCreated, d.agentCreateProject))
	mux.HandleFunc("POST /api/v1/projects/{id}/sync/start", projectCommand(d, http.StatusOK, d.agentStartSync))
	mux.HandleFunc("POST /api/v1/projects/{id}/sync/stop", projectCommand(d, http.StatusOK, d.agentStopSync))
	mux.HandleFunc("POST /api/v1/projects/{id}/invitations/code", projectCommand(d, http.StatusCreated, d.agentCreateCode))
	mux.HandleFunc("POST /api/v1/projects/{id}/invitations/direct", projectCommand(d, http.StatusOK, d.agentInviteDevice))
	mux.HandleFunc("POST /api/v1/join", projectCommand(d, http.StatusAccepted, d.agentJoin))
	mux.HandleFunc("POST /api/v1/invitations/respond", projectCommand(d, http.StatusOK, d.agentRespondInvitation))
	mux.HandleFunc("POST /api/v1/projects/{id}/admission", projectCommand(d, http.StatusOK, d.agentDecideAdmission))
}

// Desktop operations accept the same inputs and take the same session locks as the UI.
// An HTTP caller cannot supply an executable for the app to run.
func projectCommand[In any](d *Desktop, success int, run func(string, In) (any, error)) http.HandlerFunc {
	return projectCommandContext(d, success, func(_ context.Context, id string, input In) (any, error) { return run(id, input) })
}

func projectCommandContext[In any](d *Desktop, success int, run func(context.Context, string, In) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id != "" {
			if _, ok := d.agentProjectEntry(w, id); !ok {
				return
			}
		}
		var input In
		_, noArguments := any(input).(struct{})
		if !noArguments || r.ContentLength != 0 {
			var body *In
			if !decodeAgentBody(w, r, 128<<10, &body) || body == nil {
				writeAgentError(w, http.StatusBadRequest, "invalid_arguments")
				return
			}
			input = *body
		}
		// Starting the engine and configuring several folders can exceed the
		// normal HTTP write timeout, especially on the first run.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		result, err := run(r.Context(), id, input)
		if err != nil {
			status := http.StatusConflict
			switch {
			case errors.Is(err, errProjectArgument):
				status = http.StatusBadRequest
			case errors.Is(err, projects.ErrSpaceMissing):
				status = http.StatusNotFound
			}
			writeAgentRefusal(w, status, "project_operation_rejected", agentMessage(err))
			return
		}
		writeAgentJSON(w, success, result)
	}
}

var errProjectArgument = errors.New("invalid project arguments")

func localSpace(id string) string {
	if id == "" {
		return projects.DefaultSpaceID
	}
	return id
}

func (d *Desktop) agentCreateSpace(_ string, in agentapi.CreateSpace) (any, error) {
	if !projects.ValidLabel(strings.TrimSpace(in.Name)) {
		return nil, fmt.Errorf("%w: supply a space name of 1 to 100 characters", errProjectArgument)
	}
	space, err := d.SaveProjectSpace("", in.Name)
	return agentProjectSpace(space), err
}

func (d *Desktop) agentCreateProject(_ string, in agentapi.CreateProject) (any, error) {
	if n := len(in.FolderPaths) + len(in.FolderNames); n == 0 || n > projects.MaxFolders || !projects.ValidLabel(strings.TrimSpace(in.Name)) {
		return nil, fmt.Errorf("%w: supply a project name and 1 to %d folders", errProjectArgument, projects.MaxFolders)
	}
	linked := make([]projects.Folder, 0, len(in.FolderPaths))
	for _, path := range in.FolderPaths {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%w: linked folders require absolute paths", errProjectArgument)
		}
		linked = append(linked, projects.Folder{Path: path})
	}
	if err := checkSharedFolders(linked, d.root); err != nil {
		return nil, fmt.Errorf("%w: %w", errProjectArgument, err)
	}
	state, err := d.CreateProjectWithFolders(localSpace(in.SpaceID), in.Name, in.FolderPaths, in.FolderNames, "")
	if err != nil {
		return nil, err
	}
	return agentProjectDetail(state.Entry.ID, state), nil
}

func (d *Desktop) agentStartSync(id string, _ struct{}) (any, error) {
	state, err := d.OpenProject(id, "")
	return agentProjectDetail(id, state), err
}

func (d *Desktop) agentStopSync(id string, _ struct{}) (any, error) {
	d.StopProject(id)
	return map[string]any{"id": id, "running": false}, nil
}

func (d *Desktop) agentCreateCode(id string, in agentapi.InviteCode) (any, error) {
	if !lan.IsLocalIPv4(in.Host) {
		return nil, fmt.Errorf("%w: choose a local IPv4 address reachable by the joining device", errProjectArgument)
	}
	invite, err := d.CreateCode(id, in.Host)
	return map[string]any{"code": invite.Code, "expires": invite.Expires}, err
}

func (d *Desktop) agentJoin(_ string, in agentapi.Join) (any, error) {
	id, err := d.JoinInSpace(localSpace(in.SpaceID), in.Code, "")
	return map[string]string{"id": id}, err
}

func (d *Desktop) agentInviteDevice(id string, in agentapi.InviteDevice) (any, error) {
	err := d.SendDirectInvitation(id, in.PeerID)
	return map[string]string{"id": id, "peer_id": in.PeerID}, err
}

func (d *Desktop) agentRespondInvitation(_ string, in agentapi.InvitationResponse) (any, error) {
	if in.InvitationID == "" || (in.Decision != "accept" && in.Decision != "decline") {
		return nil, fmt.Errorf("%w: specify an invitation ID and accept or decline", errProjectArgument)
	}
	id, err := d.RespondDirectInvitation(in.InvitationID, in.Decision == "accept", "")
	return map[string]string{"id": id, "decision": in.Decision}, err
}

func (d *Desktop) agentDecideAdmission(id string, in agentapi.Admission) (any, error) {
	if !deviceIDPattern.MatchString(in.DeviceID) || (in.Decision != "approve" && in.Decision != "decline") {
		return nil, fmt.Errorf("%w: specify a pending device ID and approve or decline", errProjectArgument)
	}
	var state DesktopState
	var err error
	if in.Decision == "approve" {
		state, err = d.ApproveGuestWithCode(id, in.DeviceID, in.ApprovalCode)
	} else {
		state, err = d.DecideGuest(id, in.DeviceID, false)
	}
	return agentProjectDetail(id, state), err
}

func (d *Desktop) agentNearby(w http.ResponseWriter, _ *http.Request) {
	state := d.Nearby()
	devices := make([]map[string]any, 0, len(state.Devices))
	for _, device := range state.Devices {
		devices = append(devices, map[string]any{"id": device.ID, "name": device.Name, "can_invite": device.CanInvite, "name_conflict": device.NameConflict})
	}
	inbox := make([]map[string]any, 0, len(state.Invitations))
	for _, offer := range state.Invitations {
		if offer.Ended == "" {
			inbox = append(inbox, map[string]any{"id": offer.ID, "sender": offer.Sender, "sender_id": offer.SenderID, "name_conflict": offer.NameConflict, "project": offer.Project, "expires": offer.Expires})
		}
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"devices": devices, "invitations": inbox, "direct_ready": state.DirectReady, "error": state.Error})
}

type agentProjectState struct {
	agentProject
	Role            string         `json:"role,omitempty"`
	Sync            SyncStatus     `json:"sync"`
	Pending         map[string]any `json:"pending_request,omitempty"`
	Sent            map[string]any `json:"sent_invitation,omitempty"`
	WaitingDeviceID string         `json:"waiting_device_id,omitempty"`
	ApprovalCode    string         `json:"approval_code,omitempty"`
	JoinError       string         `json:"join_error,omitempty"`
	JoinDeletions   int            `json:"join_deletions,omitempty"`
	// Compute profiles that this PC rejected, by folder ID.
	ProfileProblems map[string][]handoff.ProfileProblem `json:"compute_profile_problems,omitempty"`
}

func agentProjectDetail(id string, state DesktopState) agentProjectState {
	info := agentProjectState{
		agentProject: agentProject{ID: id, Folders: []agentFolder{}},
		Sync:         state.Sync, WaitingDeviceID: state.WaitingID, ApprovalCode: state.ApprovalCode,
		JoinError: state.JoinError, JoinDeletions: state.JoinDeletions,
	}
	if state.State == stateStarting || state.State == stateUnknown {
		info.Sync.Starting = true // The engine has not described the project yet, so the numbers do not count.
	}
	if state.Entry != nil {
		info.agentProject = describeAgentProject(*state.Entry)
		info.Role = state.Entry.Role
		if state.Entry.CanManage() {
			info.Role = "host"
		}
	}
	if p := state.Pending; p != nil {
		info.Pending = map[string]any{"device_id": p.DeviceID, "name": p.Name, "address": p.Address, "requires_code": p.RequiresCode}
	}
	if s := state.Sent; s != nil {
		info.Sent = map[string]any{"name": s.Name, "expires": s.Expires}
		if s.DeviceID != "" { // Whoever used a connection code need not be nearby.
			info.Sent["peer_id"] = s.DeviceID
		}
		if s.Outcome != "" {
			info.Sent["outcome"] = s.Outcome
		}
	}
	return info
}

func (d *Desktop) agentProjectInfo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !projects.ValidEntryID(id) {
		writeAgentError(w, http.StatusNotFound, "project_not_found")
		return
	}
	state, err := d.agentStatus(id)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "project_status_unavailable")
		return
	}
	if state.Entry == nil && state.WaitingID == "" {
		entry, err := d.registry().Read(id)
		switch {
		case err == nil:
			state.Entry = &entry
		case !errors.Is(err, os.ErrNotExist):
			writeAgentError(w, http.StatusInternalServerError, "project_library_unavailable")
			return
		case state.Sync.Error == "":
			writeAgentError(w, http.StatusNotFound, "project_not_found")
			return
		}
	}
	info := agentProjectDetail(id, state)
	d.mu.Lock()
	for _, folder := range info.Folders {
		if problems := d.profileProblems[folder.ID]; len(problems) != 0 {
			if info.ProfileProblems == nil {
				info.ProfileProblems = map[string][]handoff.ProfileProblem{}
			}
			info.ProfileProblems[folder.ID] = problems
		}
	}
	d.mu.Unlock()
	writeAgentJSON(w, http.StatusOK, info)
}

func (d *Desktop) agentStatus(id string) (DesktopState, error) {
	if guest := d.supervisedGuest; guest != nil {
		guest.mu.Lock()
		defer guest.mu.Unlock()
		if (guest.active != nil && guest.active.ID == id) || (guest.waiting != nil && guestEntryID(guest.waiting.code) == id) {
			return guest.state()
		}
	}
	return d.Status(id)
}
