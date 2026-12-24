package taskmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// What a client may assume about a tool. Without hints the protocol treats a
// tool as destructive, which fits those that act on another PC, on sync or on
// access to a project.
var (
	no        = false
	reads     = mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
	readsPeer = mcp.ToolAnnotations{ReadOnlyHint: true}
	reports   = mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no}
	acts      = mcp.ToolAnnotations{}
)

// Claude Code lists most tools only by name and has the agent look each one up
// before its first use. The task tools belong to every edit, so they are ready.
var loaded = mcp.Meta{"anthropic/alwaysLoad": true}

// Return only the public report to the MCP client.
type report struct {
	ID                string                   `json:"id"`
	Agent             string                   `json:"agent"`
	Device            string                   `json:"device"`
	Title             string                   `json:"title"`
	Scope             string                   `json:"scope"`
	Status            string                   `json:"status"`
	Provisional       bool                     `json:"provisional,omitempty"`
	NeedsConfirmation bool                     `json:"needs_confirmation,omitempty"`
	AwaitingReport    bool                     `json:"awaiting_report,omitempty"`
	Note              string                   `json:"note"`
	Revision          uint64                   `json:"revision"`
	CreatedAt         string                   `json:"created_at"`
	UpdatedAt         string                   `json:"updated_at"`
	Overlaps          []agentapi.ScopeMatch    `json:"overlaps,omitzero"`
	FileConflicts     *agentapi.ScopeConflicts `json:"file_conflicts,omitempty"`
	Checkpoint        *agentapi.Checkpoint     `json:"checkpoint,omitempty"`
	CompletionReview  *agentapi.TaskAnswer     `json:"completion_review,omitempty"`

	InUnsharedWorktree bool `json:"in_unshared_worktree,omitempty"`
}

type taskList struct {
	Tasks []report `json:"tasks"`
	agentapi.ListRange
}
type listInput struct {
	Status string `json:"status,omitempty" jsonschema:"Filter by working or completed. Omit for all tasks."`
	agentapi.ListPage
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

// server offers the folder tools. The folder is nil while the app is closed.
func (c *connection) server(version string, folder *folderBinding) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "syncworking", Version: version}, &mcp.ServerOptions{
		Instructions: c.folderInstructions(folder),
	})
	if folder != nil {
		c.addPeerTools(server, folder)
	} else {
		offerWhenRunning(server, func(ctx context.Context) error {
			folder, err := c.bind(ctx)
			if err == nil {
				c.addPeerTools(server, folder)
			}
			return err
		})
	}
	server.AddReceivingMiddleware(c.observeMCP)
	mcp.AddTool(server, &mcp.Tool{Name: "list_tasks", Description: "Read agent reports from this shared folder, including synced peers.", Annotations: &reads, Meta: loaded}, c.list)
	mcp.AddTool(server, &mcp.Tool{Name: "start_task", Description: "Register your assignment before editing. Call it again with the same private key to retry, to resume open work or to change its title and paths. Empty overlaps mean that no other open task or handoff names these paths. A task with in_unshared_worktree changes them in a Git worktree of its own PC, and the others receive the result after the merge.", Annotations: &reports, Meta: loaded}, c.start)
	mcp.AddTool(server, &mcp.Tool{Name: "update_task", Description: "Report progress or a blocker on your own active task.", Annotations: &reports, Meta: loaded}, c.change("working"))
	mcp.AddTool(server, &mcp.Tool{Name: "complete_task", Description: "Complete your task. Put the result or handoff, and any commit hash, in note. It also answers an open completion question about the task.", Annotations: &reports, Meta: loaded}, c.change("completed"))
	addFolderTool[agentapi.AskTask, agentapi.TaskQuestion](server, c, "task-questions", "ask_task", "Ask the originating PC about a task. Use kind=completion to request verification and closure at its current revision. An agent there can answer only while it runs. Read the answer with wait_for_work or with list_task_questions and asked_here=true. If none arrives, ask the user before editing the same files.", &reports)
	addFolderTool[agentapi.QuestionFilter, agentapi.TaskQuestions](server, c, "task-questions", "list_task_questions", "Read task questions and replies. Set inbox=true for unanswered questions on this PC, asked_here=true for your own, or task_id to follow a conversation.", &reads)
	addFolderTool[agentapi.AnswerTask, agentapi.TaskQuestion](server, c, "task-questions", "answer_task_question", "Answer on the originating PC. For a completion check, verify the whole assignment, supply the question's task_revision, outcome and concrete evidence. A completed verdict closes that revision.", &reports)
	c.addHandoffTools(server)
	mcp.AddTool(server, &mcp.Tool{Name: "wait_for_work", Description: "Wake this agent when a handoff, a reply, a task question or an answer arrives. Repeat with the last cursor to receive only what is new since then. Read the named record for details. The files of a completed handoff are here once it has delivered=true.", Annotations: &reads}, c.waitForWork)
	addFolderTool[agentapi.CheckScope, agentapi.ScopeResult](server, c, "tasks", "check_work_scope", "Find open tasks and handoff outputs overlapping planned edits, including parent directories. Pass your own task_id to leave your task out. Also returns known local file conflict pairs. Follow next_offset with the same paths to read another page.", &reads)
	addFolderTool[agentapi.CheckSync, agentapi.FolderSync](server, c, "sync", "check_sync", "See whether this shared folder is up to date, which other PCs are connected and how much each has yet to receive. Name files to learn who saved the latest version, when, and which connected PCs have it, for example when the user asks whether a change has arrived. A file is unread until sync notices its last change, usually for some seconds, and stays so if a rule in .stignore excludes it.", &reads)
	addFolderTool[agentapi.ConflictPair, agentapi.FileComparison](server, c, "conflicts", "compare_workspace_conflict", "Read line differences for one file_conflicts pair from start_task or check_work_scope. Pass both paths exactly as returned. The original has the version of the PC in replaced_by or a later edit. The copy has what another PC had saved. After the review, merge what is needed into the original and delete the copy. Sync passes both changes on.", &reads)
	return server
}

// Modern clients discover a server without sending the older initialized
// notification. Both exchanges confirm a real stdio client on this folder.
func (c *connection) observeMCP(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		if err == nil && (method == "server/discover" || method == "notifications/initialized") {
			if c.expectedFolder == "" && c.clientName == "codex" {
				session, ok := req.GetSession().(*mcp.ServerSession)
				if !ok || session.InitializeParams() == nil || session.InitializeParams().ClientInfo == nil ||
					!strings.Contains(strings.ToLower(session.InitializeParams().ClientInfo.Name), "codex") {
					return result, err
				}
			}
			c.mu.Lock()
			c.contact = "mcp" // a later bind reports it if the app is closed now
			c.mu.Unlock()
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			_, _ = c.lookup(ctx, "mcp")
		}
		return result, err
	}
}

func (c *connection) list(ctx context.Context, _ *mcp.CallToolRequest, in listInput) (*mcp.CallToolResult, taskList, error) {
	var out taskList
	filter := url.Values{"status": {in.Status}, "limit": {strconv.Itoa(in.Limit)}, "offset": {strconv.Itoa(in.Offset)}}
	err := c.request(ctx, http.MethodGet, "/tasks", filter.Encode(), "", nil, &out)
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
	err := c.request(ctx, http.MethodPut, "/tasks", "", normalizedKey(in.TaskKey), body, &out)
	return out, err
}

func (c *connection) change(status string) mcp.ToolHandlerFor[changeInput, report] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in changeInput) (*mcp.CallToolResult, report, error) {
		var out report
		key := normalizedKey(in.TaskKey)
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
		err := c.request(ctx, http.MethodPatch, "/tasks", "", key, body, &out)
		return nil, out, err
	}
}

func (c *connection) taskByKey(ctx context.Context, key string) (report, error) {
	var task report
	folder, err := c.bind(ctx)
	if err != nil {
		return task, err
	}
	err = c.request(ctx, http.MethodGet, "/tasks/"+manifest.ScopedID("task", folder.FolderID, key), "", key, nil, &task)
	return task, err
}

// addFolderTool passes a call on to the folder route with the tool's name.
func addFolderTool[In, Out any](s *mcp.Server, c *connection, group, name, description string, hints *mcp.ToolAnnotations) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: description, Annotations: hints}, func(ctx context.Context, req *mcp.CallToolRequest, _ In) (*mcp.CallToolResult, Out, error) {
		var out Out
		args, err := arguments(req)
		if err == nil {
			err = c.request(ctx, http.MethodPost, "/"+group+"/"+name, "", "", args, &out)
		}
		return nil, out, err
	})
}

// arguments keeps the values as the client sent them, so that an explicit zero
// stays different from an omitted field. The SDK has already validated them.
func arguments(req *mcp.CallToolRequest) (map[string]any, error) {
	args := make(map[string]any)
	if raw := req.Params.Arguments; len(raw) != 0 {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&args); err != nil {
			return nil, err
		}
	}
	for name, value := range args {
		if key, ok := value.(string); ok && strings.HasSuffix(name, "_key") {
			args[name] = normalizedKey(key)
		}
	}
	return args, nil
}

// Private keys are UUIDs. Accept the usual hyphenated spelling as well.
func normalizedKey(key string) string {
	if len(key) == 36 && key[8] == '-' && key[13] == '-' && key[18] == '-' && key[23] == '-' {
		key = strings.ReplaceAll(key, "-", "")
	}
	return strings.ToLower(key)
}
