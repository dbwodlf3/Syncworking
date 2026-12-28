package taskmcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const project = "/projects/{id}"

type projectTarget struct {
	ProjectID string `json:"project_id" jsonschema:"Local project ID from list_projects, create_project or join_project."`
}

type projectPage struct {
	projectTarget
	agentapi.ListPage
}

type projectTasks struct {
	projectPage
	Status string `json:"status,omitempty" jsonschema:"working or completed. Omit for all tasks."`
}

type activityFilter struct {
	projectTarget
	Days   int `json:"days,omitempty" jsonschema:"7 (default), 30, or 0 for all recorded activity."`
	Limit  int `json:"limit,omitempty" jsonschema:"Page size from 1 to 500. Defaults to 100."`
	Offset int `json:"offset,omitempty" jsonschema:"Number of rows to skip. Defaults to 0."`
}

type fileHistory struct {
	activityFilter
	DeviceID string `json:"device_id" jsonschema:"Contributor's Syncthing device ID from list_project_activity."`
	FolderID string `json:"folder_id" jsonschema:"Folder ID on the activity row."`
	Path     string `json:"path" jsonschema:"Folder-relative file path on the activity row."`
}

type fileVersion struct {
	projectTarget
	Hash string `json:"hash" jsonschema:"Version ID in the before or after field of file history. It is not the file's SHA-256."`
}

type versionPair struct {
	projectTarget
	agentapi.Versions
}

type conflictPair struct {
	projectTarget
	agentapi.ConflictPair
}

type inviteHost struct {
	projectTarget
	agentapi.InviteCode
}

type directInvite struct {
	projectTarget
	agentapi.InviteDevice
}

type guestDecision struct {
	projectTarget
	agentapi.Admission
}

// projectCapabilities tells what the running instance and this credential allow.
type projectCapabilities struct {
	CanManage       bool `json:"can_manage_projects"`
	OpenPeerDesktop bool `json:"can_open_peer_desktop"`
	PairPeerSSH     bool `json:"can_pair_peer_ssh"`
	SendPeerSecret  bool `json:"can_send_peer_secret"`
}

func (a *localAPI) projectCapabilities(ctx context.Context) (*projectCapabilities, error) {
	var caps projectCapabilities
	if err := a.do(ctx, "GET", "/projects", nil, nil, nil, &caps); err != nil {
		return nil, err
	}
	return &caps, nil
}

func runProjectServer(ctx context.Context, api *localAPI, version string) error {
	caps, err := api.projectCapabilities(ctx)
	if err != nil && !errors.Is(err, errNotRunning) {
		return err
	}
	return api.projectServer(version, caps).Run(ctx, &mcp.StdioTransport{})
}

// projectServer offers the project tools. The capabilities are nil while the app is closed.
func (a *localAPI) projectServer(version string, caps *projectCapabilities) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "syncworking-projects", Version: version}, &mcp.ServerOptions{
		Instructions: projectInstructions(caps),
	})
	if caps != nil {
		a.addManagementTools(s, caps)
	} else {
		offerWhenRunning(s, func(ctx context.Context) error {
			caps, err := a.projectCapabilities(ctx)
			if err == nil {
				a.addManagementTools(s, caps)
			}
			return err
		})
	}
	addProjectTool[struct{}](s, a, "list_projects", "List this computer's project spaces, projects, shared folders and their local paths.", "GET", "/projects", &reads)
	addProjectTool[projectTarget](s, a, "get_project", "Read folder IDs, names and absolute local paths, project role, sync state, devices and pending invitations. remaining counts what this PC has yet to receive.", "GET", project, &reads)
	addProjectTool[projectTasks](s, a, "list_project_tasks", "List task reports across this project's folders, including older project-wide tasks.", "GET", project+"/tasks", &reads)
	addProjectTool[struct {
		projectTarget
		agentapi.QuestionFilter
	}](s, a, "list_project_task_questions", "Read questions and answers across the project, including legacy tasks. Set inbox=true for unanswered questions on this PC.", "POST", project+"/task-questions/list_task_questions", &reads)
	addProjectTool[projectPage](s, a, "list_project_handoffs", "Read compute handoff summaries from all shared folders in the project.", "GET", project+"/handoffs", &reads)
	addProjectTool[projectPage](s, a, "get_project_cluster", "See active tasks, handoffs, local actions and recent worker offers across the project's folders. Use a folder MCP connection to request work.", "POST", project+"/cluster", &reads)
	addProjectTool[activityFilter](s, a, "list_project_activity", "List the latest change per device and file, newest first. Signed records take precedence. author_verified identifies signatures from the named device. Retry the same call after retry_after_ms when status is indexing.", "GET", project+"/activity", &reads)
	addProjectTool[fileHistory](s, a, "get_file_history", "Get this device's recorded changes to a file, newest first, with version hashes and author_verified. time is when the device noticed the change. An entry without before starts the record of the file. Unsigned historical claims are unverified. Retry after retry_after_ms when status is indexing.", "GET", project+"/activity/history", &reads)
	addProjectTool[fileVersion](s, a, "get_file_version", "Read a recorded text snapshot by hash and its availability mode.", "GET", project+"/activity/version", &reads)
	addProjectTool[versionPair](s, a, "compare_file_versions", "Compare two recorded text snapshots and return line-level changes or the availability mode.", "POST", project+"/activity/compare", &reads)
	addProjectTool[projectTarget](s, a, "list_project_conflicts", "List known file conflicts with their original and copy paths.", "GET", project+"/conflicts", &reads)
	addProjectTool[conflictPair](s, a, "compare_conflict_files", "Compare an original and one of its listed conflict copies.", "POST", project+"/conflicts/compare", &reads)
	addProjectTool[struct {
		projectTarget
		agentapi.CompleteLocalTask
	}](s, a, "complete_local_task", "After verifying an assignment finished on this PC, close its report even if the original private key was lost. Requires the observed revision.", "POST", project+"/tasks/complete", &reports)
	addProjectTool[struct {
		projectTarget
		agentapi.AskTask
	}](s, a, "ask_project_task", "Ask the originating PC about a project task, including legacy tasks. Use kind=completion to request verification.", "POST", project+"/task-questions/ask_task", &reports)
	addProjectTool[struct {
		projectTarget
		agentapi.AnswerTask
	}](s, a, "answer_project_task_question", "Answer a project task question on its originating PC. For completion checks supply task_revision, outcome and evidence. A confirmed completion closes that revision.", "POST", project+"/task-questions/answer_task_question", &reports)
	return s
}

func (a *localAPI) addManagementTools(s *mcp.Server, caps *projectCapabilities) {
	if !caps.CanManage {
		return
	}
	addProjectTool[struct {
		projectTarget
		agentapi.PeerSSH
	}](s, a, "check_peer_ssh", "Check a named direct LAN device's SSH banner and login. Only login=authenticated supplies native ssh_argv and paired remote project folder paths.", "POST", project+"/ssh/check", &readsPeer)
	if caps.SendPeerSecret {
		addProjectTool[struct {
			projectTarget
			agentapi.PeerSecret
		}](s, a, "send_peer_secret", sendSecretDescription, "POST", project+"/secrets/send", &acts)
	}
	if caps.PairPeerSSH {
		addProjectTool[struct {
			projectTarget
			agentapi.PeerSSH
		}](s, a, "request_peer_ssh", requestSSHDescription, "POST", project+"/ssh/request", &acts)
		addProjectTool[struct {
			projectTarget
			agentapi.PeerGitStatus
		}](s, a, "get_peer_git_status", "Run git status over native SSH on the paired PC in the selected project folder; return the exit code and output.", "POST", project+"/ssh/git-status", &readsPeer)
	}
	if caps.OpenPeerDesktop {
		addProjectTool[struct {
			projectTarget
			agentapi.PeerDesktop
		}](s, a, "open_peer_desktop", "Open the chosen direct LAN PC in a visible Moonlight window after desktop use is authorized. For a proposed spare PC, pass ready_folder_id and any min_resources to recheck its receiver before launch. Requires prior Moonlight/Sunshine pairing. Inspect the returned viewer PID with your local computer-use tool and continue in the same window.", "POST", project+"/desktop/open", &acts)
	}
	addProjectTool[agentapi.CreateSpace](s, a, "create_project_space", "Create a project space in this computer's library.", "POST", "/spaces", &acts)
	addProjectTool[agentapi.CreateProject](s, a, "create_project", "Create a Manager project and start syncing its linked or newly created folders.", "POST", "/projects", &acts)
	addProjectTool[projectTarget](s, a, "start_sync", "Start or resume sync for one registered project.", "POST", project+"/sync/start", &acts)
	addProjectTool[projectTarget](s, a, "stop_sync", "Stop sync for one project and keep its registration and files.", "POST", project+"/sync/stop", &acts)
	addProjectTool[inviteHost](s, a, "create_invite_code", "Create a single-device connection code on the running Manager. Give it to the intended participant.", "POST", project+"/invitations/code", &acts)
	addProjectTool[agentapi.Join](s, a, "join_project", "Request to join with a connection code. Poll get_project with the returned local ID for the Manager's decision. If this computer already has the project, ask the user first, because what either side has deleted meanwhile is then deleted on the other one too. join_error and join_deletions in get_project show what a person has to resolve in the app.", "POST", "/join", &acts)
	addProjectTool[struct{}](s, a, "list_nearby_devices", "List nearby PCs and incoming direct invitations on this computer.", "GET", "/nearby", &reads)
	addProjectTool[directInvite](s, a, "invite_device", "Send a direct invitation to a nearby PC from a running Manager project.", "POST", project+"/invitations/direct", &acts)
	addProjectTool[agentapi.InvitationResponse](s, a, "respond_to_invitation", "Accept or decline an incoming direct invitation. On acceptance, read the approval code with get_project. If this computer already has the project, ask the user first as for join_project.", "POST", "/invitations/respond", &acts)
	addProjectTool[guestDecision](s, a, "decide_join_request", "Approve or decline the identified device's pending request. Approval grants two-way editing access to this project.", "POST", project+"/admission", &acts)
}

func addProjectTool[In any](s *mcp.Server, a *localAPI, name, description, method, route string, hints *mcp.ToolAnnotations) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: description, Annotations: hints}, func(ctx context.Context, req *mcp.CallToolRequest, _ In) (*mcp.CallToolResult, map[string]any, error) {
		args, err := arguments(req)
		if err != nil {
			return nil, nil, err
		}
		path := route
		if strings.Contains(path, "{id}") {
			id, _ := args["project_id"].(string)
			if !projects.ValidEntryID(id) {
				return nil, nil, errors.New("supply a valid local project_id from list_projects or join_project")
			}
			path = strings.Replace(path, "{id}", id, 1)
			delete(args, "project_id")
		}
		query := url.Values{}
		var body any
		if method == http.MethodGet {
			for key, value := range args {
				query.Set(key, fmt.Sprint(value))
			}
		} else {
			body = args
		}
		// Give one MCP read time to finish an ordinary cold index. A very large
		// project returns progress and the next call resumes the same scan.
		until := time.Now().Add(5 * time.Second)
		for {
			var out map[string]any
			err := a.do(ctx, method, path, query, nil, body, &out)
			if err != nil || method != http.MethodGet || out["status"] != "indexing" || time.Now().After(until) {
				return nil, out, err
			}
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
	})
}
