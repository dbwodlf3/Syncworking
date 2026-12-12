package taskmcp

import (
	"bytes"
	"context"
	"encoding/json"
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

type projectTarget struct {
	ProjectID string `json:"project_id" jsonschema:"Local project ID from list_projects, create_project or join_project."`
}

type projectTasks struct {
	projectTarget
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
	Hash string `json:"hash" jsonschema:"Recorded before or after hash from file history."`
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

func (c *connection) runProjectServer(ctx context.Context, version string) error {
	var caps struct {
		CanManage       *bool `json:"can_manage_projects"`
		OpenPeerDesktop bool  `json:"can_open_peer_desktop"`
		PairPeerSSH     bool  `json:"can_pair_peer_ssh"`
		SendPeerSecret  bool  `json:"can_send_peer_secret"`
	}
	if err := c.do(ctx, "GET", "/projects", nil, "", nil, &caps); err != nil {
		return err
	}
	if caps.CanManage == nil {
		return errors.New("update the running Syncworking instance to a version with the project API")
	}
	return c.projectServer(version, *caps.CanManage, caps.OpenPeerDesktop, caps.PairPeerSSH, caps.SendPeerSecret).Run(ctx, &mcp.StdioTransport{})
}

func (c *connection) projectServer(version string, canManage, canOpenPeerDesktop, canPairPeerSSH, canSendPeerSecret bool) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "syncworking-projects", Version: version}, &mcp.ServerOptions{
		Instructions: projectInstructions(canManage, canOpenPeerDesktop, canPairPeerSSH),
	})
	const project = "/projects/{id}"
	addProjectTool[struct{}](s, c, "list_projects", "List this computer's project spaces, projects, shared folders and their local paths.", "GET", "/projects", true)
	addProjectTool[projectTarget](s, c, "get_project", "Read folder IDs, names and absolute local paths, project role, sync state, devices and pending invitations.", "GET", project, true)
	addProjectTool[projectTasks](s, c, "list_project_tasks", "List task reports across this project's folders, including older project-wide tasks.", "GET", project+"/tasks", true)
	addProjectTool[struct {
		projectTarget
		agentapi.QuestionFilter
	}](s, c, "list_project_task_questions", "Read questions and answers across the project, including legacy tasks. Set inbox=true for unanswered questions on this PC.", "POST", project+"/task-questions/list_task_questions", true)
	addProjectTool[projectTarget](s, c, "list_project_handoffs", "Read compute handoff summaries from all shared folders in the project.", "GET", project+"/handoffs", true)
	addProjectTool[activityFilter](s, c, "list_project_activity", "List the latest change per device and file, newest first. Signed records take precedence. author_verified identifies signatures from the named device. Retry the same call after retry_after_ms when status is indexing.", "GET", project+"/activity", true)
	addProjectTool[fileHistory](s, c, "get_file_history", "Get this device's recorded changes to a file, newest first, with version hashes and author_verified. Unsigned historical claims are unverified. Retry after retry_after_ms when status is indexing.", "GET", project+"/activity/history", true)
	addProjectTool[fileVersion](s, c, "get_file_version", "Read a recorded text snapshot by hash and its availability mode.", "GET", project+"/activity/version", true)
	addProjectTool[versionPair](s, c, "compare_file_versions", "Compare two recorded text snapshots and return line-level changes or the availability mode.", "POST", project+"/activity/compare", true)
	addProjectTool[projectTarget](s, c, "list_project_conflicts", "List known file conflicts with their original and copy paths.", "GET", project+"/conflicts", true)
	addProjectTool[conflictPair](s, c, "compare_conflict_files", "Compare an original and one of its listed conflict copies.", "POST", project+"/conflicts/compare", true)
	addProjectTool[struct {
		projectTarget
		agentapi.CompleteLocalTask
	}](s, c, "complete_local_task", "After verifying an assignment finished on this PC, close its report even if the original private key was lost. Requires the observed revision.", "POST", project+"/tasks/complete", false)
	addProjectTool[struct {
		projectTarget
		agentapi.AskTask
	}](s, c, "ask_project_task", "Ask the originating PC about a project task, including legacy tasks. Use kind=completion to request verification.", "POST", project+"/task-questions/ask_task", false)
	addProjectTool[struct {
		projectTarget
		agentapi.AnswerTask
	}](s, c, "answer_project_task_question", "Answer a project task question on its originating PC. For completion checks supply task_revision, outcome and evidence. A confirmed completion closes that revision.", "POST", project+"/task-questions/answer_task_question", false)
	if canManage {
		addProjectTool[struct {
			projectTarget
			agentapi.PeerSSH
		}](s, c, "check_peer_ssh", "Check a named direct LAN device's SSH banner and login. Only login=authenticated supplies native ssh_argv and paired remote project folder paths.", "POST", project+"/ssh/check", true)
		if canSendPeerSecret {
			addProjectTool[struct {
				projectTarget
				agentapi.PeerSecret
			}](s, c, "send_peer_secret", sendSecretDescription, "POST", project+"/secrets/send", false)
		}
		if canPairPeerSSH {
			addProjectTool[struct {
				projectTarget
				agentapi.PeerSSH
			}](s, c, "request_peer_ssh", "Request first-time SSH pairing for the named direct LAN PC. The receiving user approves it in Syncworking.", "POST", project+"/ssh/request", false)
			addProjectTool[struct {
				projectTarget
				agentapi.PeerGitStatus
			}](s, c, "get_peer_git_status", "Run git status over native SSH on the paired PC in the selected project folder; return the exit code and output.", "POST", project+"/ssh/git-status", true)
		}
		if canOpenPeerDesktop {
			addProjectTool[struct {
				projectTarget
				agentapi.PeerDesktop
			}](s, c, "open_peer_desktop", "Open the chosen direct LAN PC in a visible Moonlight window after desktop use is authorized. For a proposed spare PC, pass ready_folder_id and any min_resources to recheck its receiver before launch. Requires prior Moonlight/Sunshine pairing. Inspect the returned viewer PID with your local computer-use tool and continue in the same window.", "POST", project+"/desktop/open", false)
		}
		addProjectTool[agentapi.CreateSpace](s, c, "create_project_space", "Create a project space in this computer's library.", "POST", "/spaces", false)
		addProjectTool[agentapi.CreateProject](s, c, "create_project", "Create a Manager project and start syncing its linked or newly created folders.", "POST", "/projects", false)
		addProjectTool[projectTarget](s, c, "start_sync", "Start or resume sync for one registered project.", "POST", project+"/sync/start", false)
		addProjectTool[projectTarget](s, c, "stop_sync", "Stop sync for one project and keep its registration and files.", "POST", project+"/sync/stop", false)
		addProjectTool[inviteHost](s, c, "create_invite_code", "Create a single-device connection code on the running Manager. Give it to the intended participant.", "POST", project+"/invitations/code", false)
		addProjectTool[agentapi.Join](s, c, "join_project", "Request to join with a connection code. Poll get_project with the returned local ID for the Manager's decision.", "POST", "/join", false)
		addProjectTool[struct{}](s, c, "list_nearby_devices", "List nearby PCs and incoming direct invitations on this computer.", "GET", "/nearby", true)
		addProjectTool[directInvite](s, c, "invite_device", "Send a direct invitation to a nearby PC from a running Manager project.", "POST", project+"/invitations/direct", false)
		addProjectTool[agentapi.InvitationResponse](s, c, "respond_to_invitation", "Accept or decline an incoming direct invitation. On acceptance, read the approval code with get_project.", "POST", "/invitations/respond", false)
		addProjectTool[guestDecision](s, c, "decide_join_request", "Approve or decline the identified device's pending request. Approval grants two-way editing access to this project.", "POST", project+"/admission", false)
	}
	return s
}

func addProjectTool[In any](s *mcp.Server, c *connection, name, description, method, route string, readOnly bool) {
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}}
	mcp.AddTool(s, tool, func(ctx context.Context, req *mcp.CallToolRequest, _ In) (*mcp.CallToolResult, map[string]any, error) {
		// The SDK has validated the typed arguments. Use their original values
		// to preserve an explicit days=0 (all time) versus an omitted filter.
		args := make(map[string]any)
		if raw := req.Params.Arguments; len(raw) != 0 {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if err := decoder.Decode(&args); err != nil {
				return nil, nil, err
			}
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
			err := c.do(ctx, method, path, query, "", body, &out)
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
