package taskmcp

import (
	"context"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Return only the public report to the MCP client.
type report struct {
	ID                string                   `json:"id"`
	Agent             string                   `json:"agent"`
	Device            string                   `json:"device"`
	Title             string                   `json:"title"`
	Scope             string                   `json:"scope"`
	Status            string                   `json:"status"`
	NeedsConfirmation bool                     `json:"needs_confirmation,omitempty"`
	AwaitingReport    bool                     `json:"awaiting_report,omitempty"`
	Note              string                   `json:"note"`
	Revision          uint64                   `json:"revision"`
	CreatedAt         string                   `json:"created_at"`
	UpdatedAt         string                   `json:"updated_at"`
	Overlaps          []agentapi.ScopeMatch    `json:"overlaps,omitempty"`
	FileConflicts     *agentapi.ScopeConflicts `json:"file_conflicts,omitempty"`
	Checkpoint        *agentapi.Checkpoint     `json:"checkpoint,omitempty"`
	CompletionReview  *agentapi.TaskAnswer     `json:"completion_review,omitempty"`
}

type taskList struct {
	Tasks []report `json:"tasks"`
}
type listInput struct {
	Status string `json:"status,omitempty" jsonschema:"Filter by working or completed. Omit for all tasks."`
}
type startInput struct {
	TaskKey string   `json:"task_key" jsonschema:"Private UUID for this assignment. Use the hook-supplied key when available. Standard hyphenated UUIDs are also accepted. Reuse it for retries and updates."`
	Agent   string   `json:"agent" jsonschema:"Contributor and tool label, for example Editor / Codex (up to 100 characters)."`
	Title   string   `json:"title" jsonschema:"Short assignment title (up to 100 characters)."`
	Paths   []string `json:"paths,omitempty" jsonschema:"Slash-separated paths relative to the bound working directory. Omit for the whole directory. New files are allowed."`
}
type changeInput struct {
	TaskKey    string               `json:"task_key" jsonschema:"The original private key from start_task. The public task ID cannot authorize edits."`
	Revision   *uint64              `json:"revision,omitempty" jsonschema:"Last observed revision. If omitted, read the task's current revision before updating."`
	Note       string               `json:"note" jsonschema:"Progress, blocker or final handoff (up to 2048 UTF-8 bytes)."`
	Checkpoint *agentapi.Checkpoint `json:"checkpoint,omitempty" jsonschema:"Record changed files and the next step for a resumed session."`
}

func (c *connection) server(version string, peer *connection) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "syncworking", Version: version}, &mcp.ServerOptions{
		Instructions: c.folderInstructions(peer),
	})
	if peer != nil {
		peer.addPeerTools(server)
	}
	server.AddReceivingMiddleware(c.observeMCP)
	mcp.AddTool(server, &mcp.Tool{Name: "list_tasks", Description: "Read agent reports from this shared folder, including synced peers.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, c.list)
	mcp.AddTool(server, &mcp.Tool{Name: "start_task", Description: "Register your assignment before editing. Retry with the same private key and inputs."}, c.start)
	mcp.AddTool(server, &mcp.Tool{Name: "update_task", Description: "Report progress or a blocker on your own active task."}, c.change("working"))
	mcp.AddTool(server, &mcp.Tool{Name: "complete_task", Description: "Complete your task with its result or handoff and optional commit hash."}, c.change("completed"))
	addFolderTool[agentapi.AskTask, agentapi.TaskQuestion](server, c, "task-questions", "ask_task", "Ask the originating PC about a task. Use kind=completion to request verification and closure at its current revision. Read the answer after sync.", false)
	addFolderTool[agentapi.QuestionFilter, agentapi.TaskQuestions](server, c, "task-questions", "list_task_questions", "Read task questions and replies. Set inbox=true for unanswered questions on this PC, or task_id to follow a conversation.", true)
	addFolderTool[agentapi.AnswerTask, agentapi.TaskQuestion](server, c, "task-questions", "answer_task_question", "Answer on the originating PC. For a completion check, verify the whole assignment, supply the question's task_revision, outcome and concrete evidence. A completed verdict closes that revision.", false)
	c.addHandoffTools(server)
	mcp.AddTool(server, &mcp.Tool{Name: "wait_for_work", Description: "Wake this agent when a local handoff, a requester reply, a task question or an answer arrives. At idle, repeat with the last cursor. Read the named record for details.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, c.waitForWork)
	desc := "Find open tasks and handoff outputs overlapping planned edits, including parent directories."
	if c.folderConflicts {
		desc += " Also returns known local file conflict pairs. Follow next_offset with the same paths to read another page."
		addFolderTool[agentapi.ConflictPair, agentapi.FileComparison](server, c, "conflicts", "compare_workspace_conflict", "Read line differences for one file_conflicts pair from start_task or check_work_scope. Pass both paths exactly as returned.", true)
	}
	addFolderTool[agentapi.CheckScope, agentapi.ScopeResult](server, c, "tasks", "check_work_scope", desc, true)
	return server
}

// Modern clients discover a server without sending the older initialized
// notification. Both exchanges confirm a real stdio client on this folder.
func (c *connection) observeMCP(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		if err == nil && (method == "server/discover" || method == "notifications/initialized") {
			probe := *c
			probe.contact = "mcp"
			if probe.expectedFolder == "" && probe.clientName == "codex" {
				session, ok := req.GetSession().(*mcp.ServerSession)
				if !ok || session.InitializeParams() == nil || session.InitializeParams().ClientInfo == nil ||
					!strings.Contains(strings.ToLower(session.InitializeParams().ClientInfo.Name), "codex") {
					return result, err
				}
			}
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			_ = probe.bind(ctx)
		}
		return result, err
	}
}

func (c *connection) list(ctx context.Context, _ *mcp.CallToolRequest, in listInput) (*mcp.CallToolResult, taskList, error) {
	var out taskList
	err := c.request(ctx, http.MethodGet, c.folderPath+"/tasks", in.Status, "", nil, &out)
	return nil, out, err
}

func (c *connection) start(ctx context.Context, _ *mcp.CallToolRequest, in startInput) (*mcp.CallToolResult, report, error) {
	out, err := c.registerTask(ctx, in, false)
	return nil, out, err
}

func (c *connection) registerTask(ctx context.Context, in startInput, provisional bool) (report, error) {
	var out report
	if in.Paths == nil {
		in.Paths = []string{"."}
	}
	body := map[string]any{"agent": in.Agent, "title": in.Title, "paths": in.Paths}
	if provisional {
		body["provisional"] = true
	}
	err := c.request(ctx, http.MethodPut, c.folderPath+"/tasks", "", normalizedTaskKey(in.TaskKey), body, &out)
	return out, err
}

func (c *connection) change(status string) mcp.ToolHandlerFor[changeInput, report] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in changeInput) (*mcp.CallToolResult, report, error) {
		var out report
		key := normalizedTaskKey(in.TaskKey)
		if in.Revision == nil {
			current, err := c.taskByKey(ctx, key)
			if err != nil {
				return nil, out, err
			}
			in.Revision = &current.Revision
		}
		body := map[string]any{"revision": in.Revision, "status": status, "note": in.Note}
		if in.Checkpoint != nil {
			body["checkpoint"] = in.Checkpoint
		}
		err := c.request(ctx, http.MethodPatch, c.folderPath+"/tasks", "", key, body, &out)
		return nil, out, err
	}
}

func normalizedTaskKey(key string) string {
	if len(key) == 36 && key[8] == '-' && key[13] == '-' && key[18] == '-' && key[23] == '-' {
		key = strings.ReplaceAll(key, "-", "")
	}
	return strings.ToLower(key)
}

func (c *connection) taskByKey(ctx context.Context, key string) (report, error) {
	id := manifest.ScopedID("task", path.Base(c.folderPath), key)
	var task report
	err := c.request(ctx, http.MethodGet, c.folderPath+"/tasks/"+id, "", "", nil, &task)
	return task, err
}
