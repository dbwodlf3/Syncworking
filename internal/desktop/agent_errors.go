package desktop

import (
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// agentErrors tells an agent what to do about each code of the local API.
// Clients recognize the codes. Only the texts can change between versions.
var agentErrors = map[string]string{
	"unauthorized":              "This token was rejected. Read the token from the state directory of this Syncworking instance again.",
	"management_token_required": "This operation needs the management credential. Use the MCP server started with -manage, or the token in agent-api-management-token.",
	"unknown_route":             "The running Syncworking does not offer this operation. Check the method and path. If the program was updated while Syncworking was running, restart it.",
	"invalid_arguments":         "The arguments do not fit this operation. Check their names, types and formats.",

	"project_not_found":           "No project with this ID is registered on this PC. List the projects to find the right ID.",
	"project_library_unavailable": "Syncworking could not read the projects registered on this PC. Retry shortly, then check the Syncworking window.",
	"project_status_unavailable":  "Syncworking could not read the state of this project. Retry shortly, then check the Syncworking window.",
	"invalid_folder":              "This project has no folder with this folder_id. Read the project to find its folder IDs.",

	"absolute_workspace_required": "Supply the absolute path of the working directory as workspace.",
	"workspace_not_shared":        "This working directory is not in the shared folder of this connection. Open a folder that is registered in Syncworking on this PC.",
	"ambiguous_workspace":         "This working directory belongs to more than one registered folder. Remove the duplicate registration in Syncworking.",
	"invalid_workspace_paths":     "Supply paths relative to the working directory, for example docs/guide.md, or . for the whole directory. They have to stay inside the shared folder and take up to 1024 UTF-8 bytes in total.",

	"invalid_task":                 "Supply agent and title as single lines of 1 to 100 characters each. A project-wide report also needs a scope of 1 to 1024 UTF-8 bytes.",
	"invalid_agent_profile":        "Use a short public tool and account_alias in profile. Never use an email or credential. Omit profile if no alias is configured.",
	"invalid_task_id":              "Supply the task ID as 32 lowercase hex characters.",
	"invalid_task_key":             "Supply the private task key as a UUID, 32 lowercase hex characters.",
	"invalid_task_scope":           "Supply paths, optionally the public task_id of your own task, and a conflict_offset of 0 or more.",
	"invalid_status":               "Filter by status working or completed.",
	"invalid_update":               "Supply the last observed revision, status working or completed, and a note of 1 to 2048 UTF-8 bytes.",
	"invalid_checkpoint":           "A checkpoint takes up to 32 changed_paths inside the shared folder, up to 1024 UTF-8 bytes in total, and a next_step of up to 1024 UTF-8 bytes. Name a parent directory for more files.",
	"invalid_list_range":           "Use a limit from 1 to 500 and an offset of 0 or more.",
	"task_not_found":               "This task has not been registered in this folder. Check list_tasks, or register your assignment with start_task.",
	"task_changed":                 "The task was updated or completed in the meantime. Read its latest revision with list_tasks.",
	"task_id_in_use":               "This task key already belongs to a completed or different assignment. Use a new UUID for a new assignment.",
	"task_owned_by_another_agent":  "This task belongs to a different connection. Only the agent that registered it can update it.",
	"task_owned_by_another_device": "This task was registered on another PC and can be updated only there. Use ask_task to ask about it.",
	"task_store_unavailable":       "Syncworking could not read or write the shared records of this project. Retry shortly.",
	"invalid_question_body":        "The question or answer does not have the expected fields. Check their names and types.",
	"inbox_unavailable":            "Syncworking could not read the pending work of this folder. Retry shortly.",
	"cluster_unavailable":          "Syncworking could not read the task and worker records. Retry shortly.",

	"invalid_handoff_body":      "The arguments do not fit this handoff operation. Check their names, types and sizes.",
	"handoff_store_unavailable": "Syncworking could not read or write the handoff records of this project. Retry shortly.",

	"invalid_sync_paths":     "Supply up to 20 file paths relative to the working directory, for example docs/guide.md.",
	"sync_state_unavailable": "The sync engine did not answer. Retry shortly.",

	"conflicts_not_ready":       "Syncworking has not finished looking for conflict copies in this folder. Retry shortly.",
	"invalid_conflict_pair":     "Supply original and copy exactly as listed for one conflict.",
	"conflict_pair_unavailable": "This conflict pair is no longer available. Read the list of conflicts again.",
	"conflict_original_missing": "There is no file at the original path, for example because it was deleted or moved on another PC, so nothing can be compared. The copy can hold the only version. Read it, and ask the user before you delete it.",
	"comparison_failed":         "The two files could not be compared. Check that both can be read, then retry.",

	"invalid_activity_range":       "Use days 7, 30 or 0 for all time, an offset of 0 or more and a limit of 1 to 500.",
	"invalid_history_target":       "Supply device_id, folder_id and path from one row of the project activity.",
	"invalid_version_hash":         "Supply the before and after hashes from the file history.",
	"activity_busy":                "The project's activity is being read by another request. Retry shortly.",
	"activity_query_interrupted":   "Reading the project's activity took too long. Retry the same request shortly.",
	"activity_unavailable":         "Syncworking could not read the activity of this project. Retry shortly.",
	"activity_version_unavailable": "The recorded text of this version is not available on this PC.",

	"direct_peer_unavailable":              "The selected PC has no direct LAN connection for this folder, or its Syncworking does not support secret transfers.",
	"direct_peer_changed":                  "The connection to the selected PC changed during the transfer. Check the peer, then request it again.",
	"secret_inbox_unavailable":             "This PC cannot send a secret while another program or signed-in Windows account uses its TCP port 22256. Syncworking tries to open the port again every few seconds.",
	"secret_transfer_unavailable":          "This PC cannot send a secret right now. Finish the transfer that is already waiting for approval.",
	"secret_transfer_cancelled":            "The person at this PC did not approve the transfer.",
	"secret_transfer_declined":             "The person at the other PC declined the transfer or did not answer in time. Ask them before you request it again.",
	"secret_already_stored":                "The other PC already has a value for this variable. The person there has to remove its file before it can receive a new one.",
	"secret_recipient_busy":                "The person at the other PC has another transfer to answer. Retry after that.",
	"secret_not_stored":                    "The other PC could not store the value. Ask the person there to check Syncworking, then request it again.",
	"secret_delivery_unconfirmed":          "The value left this PC, but the other PC did not confirm that it stored it. Ask the person there to look for its file before you request it again.",
	"missing_or_invalid_environment_value": "Syncworking has no usable value in this environment variable. Set it for this Windows user, then restart Syncworking.",
}

func writeAgentError(w http.ResponseWriter, status int, code string) {
	writeAgentRefusal(w, status, code, agentErrors[code])
}

func writeAgentRefusal(w http.ResponseWriter, status int, code, message string) {
	writeAgentJSON(w, status, map[string]string{"error": code, "message": message})
}

// writeMissingTask recognizes a public ID that was used as the private key.
func (d *Desktop) writeMissingTask(w http.ResponseWriter, r *http.Request, entry projects.Entry) {
	message := agentErrors["task_not_found"]
	if key := r.Header.Get("X-Syncworking-Task-Key"); projects.ValidID(key) {
		if _, found, err := readAgentTask(d.projectManifestDir(entry), entry.Project.ID, key); err == nil && found {
			message = "This is the public ID of a task. Use the private task_key that its agent supplied to start_task."
		}
	}
	writeAgentRefusal(w, http.StatusNotFound, "task_not_found", message)
}

// The window shows and translates Korean errors. These are the ones that
// agents meet most often, in English.
var agentTexts = []struct {
	err  error
	text string
}{
	{errTaskChanged, agentErrors["task_changed"]},
	{errTaskMissing, "This project has no task with this ID. List its tasks to find the right one."},
	{errTaskNote, "Supply the public task_id, its latest revision and a verified result of 1 to 2048 UTF-8 bytes as note."},
	{errTaskElsewhere, "Only the PC that registered this task can complete it. Ask that PC with ask_project_task and kind=completion."},
	{errPeerDesktopOffline, "The selected device has no direct LAN connection. Check that both PCs run Syncworking and sync this project."},
	{errMoonlightMissing, "Moonlight is not installed on this PC. Install it in Syncworking under Settings, Device."},
	{errSSHNeedsPairing, "This PC has no SSH pairing with the selected device. Request one and have it approved in Syncworking on that PC."},
	{errSSHAwaiting, "The SSH request is waiting for approval in Syncworking on the other PC."},
	{errSSHPairRevoked, "The other PC declined the SSH request or revoked the approval. Request it again if you still need it."},
	{errEngineMissing, "Syncthing 2.x was not found. Choose its program in the Syncworking window."},
	{errFolderMissing, "A project folder was not found. Check its path and whether its drive is connected."},
	{errFolderReplaced, "Another directory is at the path of this project folder, so its sync is paused. A person has to put the original back, or select it with Locate folder in the Syncworking window."},
	{errFolderUnmarked, "This folder has lost its .stfolder marker, so its sync has stopped. Do not create the marker again. Other files can be missing too, and they would be deleted on every PC. A person has to select the folder again with Locate folder in the Syncworking window. A headless Linux agent has no window. Its user follows https://github.com/dbwodlf3/Syncworking/blob/main/docs/linux-agents.md#restart-sync-of-a-folder-without-its-marker instead."},
	{errSyncExited, "The sync engine stopped unexpectedly. Start sync again."},
	{errProjectOnThisPC, "This project is already on this PC and does not follow the PC that sent the invitation. Its user can accept it in the Syncworking window, which reconnects the project with its existing folders."},
	{errAdmissionClosed, "The join request was declined or its code has expired. Ask the Manager for a new code."},
	{errCodeExpired, "The connection code has expired. Ask the Manager for a new code."},
	{errInvitationPending, "This project has an open invitation or join request. Withdraw or answer it, then retry."},
	{errOwnRequestOpen, "This PC has its own open join request to the same device. A person has to complete or cancel it in the Syncworking window first. After a cancellation, an approval also deletes on that device what was deleted on this PC, without asking."},
	{errRequestEnded, "The join request was withdrawn or has expired. Invite the device again."},
	{errInboxUnavailable, "Direct invitations are not available on this PC. Use a connection code instead."},
	{errClosing, "Syncworking is shutting down."},
	{projects.ErrFolderOwned, "Another project already uses this folder or one above or below it."},
	{projects.ErrNameTaken, "This project space already has a project with this name."},
	{projects.ErrSpaceMissing, "No project space with this ID exists. List the projects to find its ID."},
}

func agentMessage(err error) string {
	text := err.Error()
	for _, known := range agentTexts {
		// The status of a folder holds only the text of its problem.
		if errors.Is(err, known.err) || text == known.err.Error() {
			return known.text
		}
	}
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Hangul, r) }) {
		return "Syncworking reports in Korean: " + text
	}
	return text
}
