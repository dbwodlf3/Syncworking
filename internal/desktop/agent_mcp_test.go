package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/taskmcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Run a real stdio child even on builders without a packaged desktop binary.
func TestMCPStdioChild(t *testing.T) {
	state := os.Getenv("SYNCWORKING_MCP_TEST_STATE")
	if state == "" {
		return
	}
	args := []string{"-state-dir", state, "-api-port", os.Getenv("SYNCWORKING_MCP_TEST_PORT")}
	if os.Getenv("SYNCWORKING_MCP_TEST_CLAUDE") == "1" {
		args = append(args, "-claude-project")
	}
	if os.Getenv("SYNCWORKING_MCP_TEST_MANAGE") == "1" {
		args = append(args, "-manage")
	}
	if id := os.Getenv("SYNCWORKING_MCP_TEST_FOLDER"); id != "" {
		args = append(args, "-folder-id", id)
	}
	if client := os.Getenv("SYNCWORKING_MCP_TEST_HOOK"); client != "" {
		args = append(args, "-task-hook", client)
	}
	if err := taskmcp.Run(context.Background(), args, "test"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func mcpSession(t *testing.T, d *Desktop, dir string, options ...string) *mcp.ClientSession {
	t.Helper()
	state, port := mcpTestAPI(t, d)
	cmd := mcpTestCommand(t, state, port, dir, options...)
	client := mcp.NewClient(&mcp.Implementation{Name: "workspace-integration", Version: "1"}, nil)
	cs, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func mcpTestAPI(t *testing.T, d *Desktop) (string, string) {
	t.Helper()
	state := t.TempDir()
	server, err := startAgentAPI(d, state, "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	_, port, err := net.SplitHostPort(server.Addr)
	if err != nil {
		t.Fatal(err)
	}
	return state, port
}

func mcpTestCommand(t *testing.T, state, port, dir string, options ...string) *exec.Cmd {
	t.Helper()
	args := append([]string{"mcp", "-state-dir", state, "-api-port", port}, options...)
	exe := os.Getenv("SYNCWORKING_TEST_MCP")
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		args = []string{"-test.run=^TestMCPStdioChild$"}
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir, cmd.Stderr = dir, os.Stderr
	cmd.Env = append(os.Environ(), "SYNCWORKING_MCP_TEST_STATE="+state, "SYNCWORKING_MCP_TEST_PORT="+port)
	if slices.Contains(options, "-manage") {
		cmd.Env = append(cmd.Env, "SYNCWORKING_MCP_TEST_MANAGE=1")
	}
	if i := slices.Index(options, "-folder-id"); i >= 0 {
		cmd.Env = append(cmd.Env, "SYNCWORKING_MCP_TEST_FOLDER="+options[i+1])
	}
	if slices.Contains(options, "-claude-project") {
		cmd.Dir = t.TempDir()
		cmd.Env = append(cmd.Env, "SYNCWORKING_MCP_TEST_CLAUDE=1", "CLAUDE_PROJECT_DIR="+dir)
	}
	if i := slices.Index(options, "-task-hook"); i >= 0 {
		cmd.Env = append(cmd.Env, "SYNCWORKING_MCP_TEST_HOOK="+options[i+1])
	}
	return cmd
}

// mcpCall repeats a call if the tool asks for it, for example because another
// program has a record open.
func mcpCall(t *testing.T, cs *mcp.ClientSession, tool string, in, out any) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		problem := mcpTry(t, cs, tool, in, out)
		if problem == "" {
			return
		}
		if !strings.HasSuffix(problem, "Retry shortly.") || time.Now().After(deadline) {
			t.Fatalf("%s: %s", tool, problem)
		}
	}
}

// mcpTry returns the problem that the tool reports. A record that has arrived
// can be missing for a moment, because the engine replaces it in two steps.
func mcpTry(t *testing.T, cs *mcp.ClientSession, tool string, in, out any) (problem string) {
	t.Helper()
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: in})
	if err != nil {
		t.Fatal(tool, err)
	}
	if r.IsError {
		return r.Content[0].(*mcp.TextContent).Text
	}
	if out != nil {
		data, err := json.Marshal(r.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(tool, err)
		}
	}
	return ""
}

func rejectedTool(t *testing.T, cs *mcp.ClientSession, name string, args any) string {
	t.Helper()
	r, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return err.Error()
	}
	if !r.IsError {
		t.Fatalf("%s unexpectedly accepted the request", name)
	}
	var message strings.Builder
	for _, content := range r.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			message.WriteString(text.Text)
		}
	}
	return message.String()
}
func putFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func awaitPeer(t *testing.T, description string, ready func() bool) {
	t.Helper()
	awaitPeerFor(t, 40*time.Second, description, ready)
}

func awaitPeerFor(t *testing.T, timeout time.Duration, description string, ready func() bool) {
	t.Helper()
	end := time.Now().Add(timeout)
	for !ready() {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for", description)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestMCPFolderScope(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Project")
	folder := entry.Project.Folders[0]
	sibling := projects.Folder{ID: entry.ID + "-02", Name: "Second", Path: t.TempDir()}
	entry.Project.Folders = append(entry.Project.Folders, sibling)
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(folder.Path, "source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := mcpSession(t, d, dir)
	b := mcpSession(t, d, sibling.Path, "-claude-project")
	inboxPath := "/api/v1/projects/" + entry.ID + "/folders/" + folder.ID + "/inbox?workspace="
	taskRequest(t, d, "GET", inboxPath+url.QueryEscape(dir), nil, 200, nil)
	taskRequest(t, d, "GET", inboxPath+url.QueryEscape(sibling.Path), nil, 403, nil)
	if instructions := a.InitializeResult().Instructions; !strings.Contains(instructions, ".git") || !strings.Contains(instructions, "git pull --ff-only") {
		t.Fatal("folder MCP session is missing the per-PC Git guidance")
	}
	if instructions := a.InitializeResult().Instructions; !strings.Contains(instructions, "ready_remote_only=true") || !strings.Contains(instructions, "no_remote_ai=true") {
		t.Fatal("folder MCP session is missing discovery for work driven by this agent")
	}
	if instructions := a.InitializeResult().Instructions; strings.Contains(instructions, "open_peer_desktop") || strings.Contains(instructions, "request_peer_ssh") {
		t.Fatal("ordinary folder connection advertised unavailable peer tools")
	}
	tools, err := a.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names, loaded []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
		if tool.Meta["anthropic/alwaysLoad"] == true {
			loaded = append(loaded, tool.Name)
		}
	}
	slices.Sort(names)
	slices.Sort(loaded)
	if strings.Join(loaded, ",") != "complete_task,list_tasks,start_task,update_task" {
		t.Fatal("Claude Code has to look up another set of tools", loaded)
	}
	if strings.Join(names, ",") != "advertise_worker,answer_task_question,ask_task,cancel_handoff,check_sync,check_work_scope,compare_workspace_conflict,complete_task,get_app_session,get_cluster,get_handoff,list_handoffs,list_task_questions,list_tasks,list_workers,manage_sessions,open_app_session,orchestrate_work,reply_handoff,report_handoff,request_handoff,run_app_script,start_task,stop_app_session,update_task,wait_for_work" {
		t.Fatal(names)
	}
	key := strings.Repeat("3", 32)
	start := map[string]any{"task_key": key, "title": "Scope check", "agent": "Editor", "paths": []string{"new/file.go"}}
	var task AgentTask
	mcpCall(t, a, "start_task", start, &task)
	if !projects.ValidID(task.ID) || task.ID == key || task.Scope != "source/new/file.go" {
		t.Fatal(task)
	}
	mcpCall(t, a, "start_task", start, nil)
	start["paths"] = []string{"../other"}
	rejectedTool(t, a, "start_task", start)
	var list struct{ Tasks []AgentTask }
	mcpCall(t, b, "list_tasks", handoff.Empty{}, &list)
	if len(list.Tasks) != 0 {
		t.Fatal("sibling leaked tasks", list)
	}
	rejectedTool(t, a, "list_tasks", map[string]any{"workspace": sibling.Path})
	change := map[string]any{"task_key": task.ID, "revision": 1, "note": "Progress"}
	rejectedTool(t, a, "update_task", change)
	change["task_key"] = key
	rejectedTool(t, b, "update_task", change)
	taskRequest(t, d, "PATCH", "/api/v1/projects/"+entry.ID+"/tasks/"+task.ID, taskUpdate{Revision: 1, Status: "working", Note: "raw bypass"}, 409, nil)
	mcpCall(t, a, "update_task", change, &task)
	mcpCall(t, a, "update_task", change, &task)
	if task.Revision != 2 {
		t.Fatal(task)
	}
	change["note"] = "Done"
	rejectedTool(t, a, "complete_task", change)
	change["revision"] = 2
	mcpCall(t, a, "complete_task", change, &task)
	if task.Status != "completed" {
		t.Fatal(task)
	}
	var worker handoff.Worker
	mcpCall(t, a, "advertise_worker", handoff.Advertise{WorkerKey: key, Agent: "Editor", Capabilities: "GPU", Available: true}, &worker)
	var peers handoff.Workers
	mcpCall(t, b, "list_workers", handoff.Empty{}, &peers)
	if len(peers.Workers) != 0 {
		t.Fatal("sibling leaked workers")
	}
	request := handoff.Request{RequestKey: key, WorkerID: worker.ID, Agent: "Sam", Title: "Render", Instructions: "Return preview", Requirements: "GPU", InputPaths: []string{}, OutputPaths: []string{"preview.png"}}
	rejectedTool(t, b, "request_handoff", request)
	for _, in := range []string{"../escape", "C:/outside", "dir\\escape", ".git/config", "missing", "."} {
		request.InputPaths = []string{in}
		rejectedTool(t, a, "request_handoff", request)
	}
	outside := t.TempDir()
	taskRequest(t, d, "GET", "/api/v1/workspace?workspace="+url.QueryEscape(outside), nil, 403, nil)
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err == nil {
		request.InputPaths = []string{"escape/file"}
		rejectedTool(t, a, "request_handoff", request)
		start["paths"] = []string{"escape/file"}
		rejectedTool(t, a, "start_task", start)
	}
	ambiguous := registerAgentProject(t, d, "Aliased")
	ambiguous.Project.Folders[0].Path = folder.Path
	saveLegacyOverlap(t, d, ambiguous)
	taskRequest(t, d, "GET", "/api/v1/workspace?workspace="+url.QueryEscape(dir), nil, 409, nil)
	rejectedTool(t, a, "list_tasks", handoff.Empty{})
	if err := d.registry().Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	rejectedTool(t, a, "list_tasks", handoff.Empty{}) // the path now resolves to a different entry
	rejectedTool(t, b, "list_handoffs", handoff.Filter{})
}

func TestMCPArtifactDelivery(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Artifacts")
	dir := filepath.Join(entry.Project.Folders[0].Path, "job-17")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	session := mcpSession(t, d, dir)
	key := strings.Repeat("a", 32)
	offer := handoff.Advertise{WorkerKey: key, Agent: "B", Capabilities: "GPU", Available: true}
	var worker handoff.Worker
	mcpCall(t, session, "advertise_worker", offer, &worker)
	spec := handoff.Request{RequestKey: strings.Repeat("d", 32), WorkerID: worker.ID, Agent: "A", Title: "Render", Instructions: "Return a preview", Requirements: "GPU", InputPaths: []string{"scene"}, OutputPaths: []string{"frame"}}
	input, output := filepath.Join(dir, "scene"), filepath.Join(dir, "frame")
	putFixture(t, input, "v1")
	var job handoff.Job
	mcpCall(t, session, "request_handoff", spec, &job)
	if job.Inputs[0].Path != "job-17/scene" || job.OutputPaths[0] != "job-17/frame" {
		t.Fatal(job)
	}
	verify := func(kind, state string, ready bool) {
		t.Helper()
		var result handoff.Detail
		mcpCall(t, session, "get_handoff", handoff.Lookup{ID: job.ID, Verify: kind}, &result)
		check := result.Verification
		if check == nil || check.AllReady != ready || len(check.Files) != 1 || check.Files[0].State != state {
			t.Fatalf("%s: %+v", kind, check)
		}
	}
	verify("outputs", "unpublished", false)
	putFixture(t, input, "v2")
	verify("inputs", "different", false)
	mcpCall(t, session, "request_handoff", spec, &job) // retry preserves the original digest
	progress := handoff.Progress{ID: job.ID, WorkerKey: key, Status: "working", Note: "Accepted"}
	rejectedTool(t, session, "report_handoff", progress)
	putFixture(t, input, "v1")
	mcpCall(t, session, "report_handoff", progress, nil)
	putFixture(t, output, "preview")
	progress.Status, progress.Revision, progress.Note = "completed", 1, "Done"
	mcpCall(t, session, "report_handoff", progress, nil)
	// Reproduce metadata arriving before bytes and an old, same-size local copy.
	if err := os.Remove(output); err != nil {
		t.Fatal(err)
	}
	verify("outputs", "pending", false)
	putFixture(t, output, "outdate")
	verify("outputs", "different", false)
	putFixture(t, output, "preview")
	verify("outputs", "ready", true)
	rejectedTool(t, session, "reply_handoff", handoff.Reply{RequestKey: spec.RequestKey, Note: "Already closed"})
	offer.Available = false
	mcpCall(t, session, "advertise_worker", offer, nil)
	spec.RequestKey = strings.Repeat("e", 32)
	rejectedTool(t, session, "request_handoff", spec)
	offer.Available = true
	mcpCall(t, session, "advertise_worker", offer, nil)
	mcpCall(t, session, "request_handoff", spec, &job)
	progress = handoff.Progress{ID: job.ID, WorkerKey: key, Status: "declined", Note: "No capacity"}
	mcpCall(t, session, "report_handoff", progress, nil)
	progress.Status, progress.Revision = "working", 1
	rejectedTool(t, session, "report_handoff", progress)
}

// Both endpoints are real stdio MCP clients connected to different Syncworking
// installations. The existing two-Syncthing test supplies the actual network.
func verifyMCPPeerHandoff(t *testing.T, host, guest *Desktop, hostProjectID, aDir, bDir string) {
	t.Helper()
	a, b := mcpSession(t, host, aDir), mcpSession(t, guest, bDir, "-claude-project")
	workerKey, requestKey, taskKey := strings.Repeat("b", 32), strings.Repeat("a", 32), strings.Repeat("c", 32)
	profile := handoff.AgentProfile{Tool: "Claude", AccountAlias: "studio"}
	var worker handoff.Worker
	mcpCall(t, b, "advertise_worker", handoff.Advertise{Profile: profile, WorkerKey: workerKey, Agent: "B / Claude", Capabilities: "GPU rendering", Available: true}, &worker)
	awaitPeer(t, "B's resource offer", func() bool {
		var list handoff.Workers
		mcpCall(t, a, "list_workers", handoff.Empty{}, &list)
		var cluster agentapi.Cluster
		mcpCall(t, a, "get_cluster", handoff.Empty{}, &cluster)
		return len(list.Workers) == 1 && list.Workers[0].ID == worker.ID && cluster.ConnectionsKnown &&
			len(cluster.Workers) == 1 && cluster.Workers[0].Profile == profile && cluster.Workers[0].Readiness == "ready"
	})
	var task AgentTask
	mcpCall(t, a, "start_task", map[string]any{"task_key": taskKey, "agent": "A / Codex", "title": "Review the preview", "paths": []string{"scene.txt"}}, &task)
	putFixture(t, filepath.Join(aDir, "scene.txt"), "scene abc")
	in := handoff.Request{RequestKey: requestKey, WorkerID: worker.ID, IfReady: true, Agent: "A / Codex", Title: "Preview", Instructions: "Render a preview", Requirements: "GPU", InputPaths: []string{"scene.txt"}, OutputPaths: []string{"preview.txt"}}
	var job handoff.Job
	mcpCall(t, a, "request_handoff", in, &job)
	mcpCall(t, a, "request_handoff", in, nil)
	var status handoff.Report
	lookup := handoff.Lookup{ID: job.ID, Verify: "inputs"}
	awaitPeer(t, "A's request and verified input on B", func() bool {
		var inbox handoff.List
		mcpCall(t, b, "list_handoffs", handoff.Filter{WorkerID: worker.ID}, &inbox)
		if len(inbox.Handoffs) != 1 {
			return false
		}
		var detail handoff.Detail
		return mcpTry(t, b, "get_handoff", lookup, &detail) == "" && detail.Verification.AllReady
	})
	var tasks struct{ Tasks []AgentTask }
	awaitPeer(t, "A's task on B", func() bool {
		mcpCall(t, b, "list_tasks", map[string]string{"status": "working"}, &tasks)
		return slices.ContainsFunc(tasks.Tasks, func(found AgentTask) bool { return found.ID == task.ID })
	})
	progress := handoff.Progress{ID: job.ID, WorkerKey: workerKey, Status: "issue", Note: "Which camera?"}
	rejectedTool(t, a, "report_handoff", progress) // even the remote worker's key is bound to its installation
	mcpCall(t, b, "report_handoff", progress, &status)
	mcpCall(t, b, "report_handoff", progress, &status)
	awaitPeer(t, "worker issue on A", func() bool {
		var d handoff.Detail
		return mcpTry(t, a, "get_handoff", lookup, &d) == "" && d.Report.Status == "issue" && d.Report.Revision == 1
	})
	reply := handoff.Reply{RequestKey: requestKey, Note: "PreviewCamera"}
	rejectedTool(t, b, "reply_handoff", reply)
	mcpCall(t, a, "reply_handoff", reply, nil)
	awaitPeer(t, "requester reply on B", func() bool {
		var d handoff.Detail
		return mcpTry(t, b, "get_handoff", lookup, &d) == "" && d.Request.Reply == "PreviewCamera" && d.Request.ReplyRevision == 1
	})
	progress.Status, progress.Note = "working", "Rendering"
	rejectedTool(t, b, "report_handoff", progress) // stale revision
	progress.Revision = status.Revision
	mcpCall(t, b, "report_handoff", progress, &status)
	progress.Revision, progress.Status, progress.Note = status.Revision, "completed", "Rendered frame 12"
	rejectedTool(t, b, "report_handoff", progress) // missing declared output
	putFixture(t, filepath.Join(bDir, "preview.txt"), "rendered frame 12")
	mcpCall(t, b, "report_handoff", progress, &status)
	if len(status.Outputs) != 1 || status.Revision != 3 {
		t.Fatal(status)
	}
	progress.Status = "working"
	rejectedTool(t, b, "report_handoff", progress)
	lookup.Verify = "outputs"
	awaitPeer(t, "verified output on A", func() bool {
		var d handoff.Detail
		return mcpTry(t, a, "get_handoff", lookup, &d) == "" && d.Report.Status == "completed" && d.Verification.AllReady && d.Verification.Files[0].State == "ready"
	})
	rows, err := host.ProjectHandoffs(hostProjectID)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	row := rows[0]
	if row.Status != "completed" || row.WorkerAgent != "B / Claude" || row.Reply != "PreviewCamera" || !slices.Equal(row.OutputPaths, []string{"preview.txt"}) {
		t.Fatal("desktop handoff row disagrees with the worker report", row)
	}
	verifyClusterAssignment(t, host, hostProjectID, row.FolderID, b, worker, workerKey)
	mcpCall(t, a, "complete_task", map[string]any{"task_key": taskKey, "revision": 1, "note": "Verified preview"}, nil)
	awaitPeer(t, "A's completion on B", func() bool {
		mcpCall(t, b, "list_tasks", map[string]string{"status": "completed"}, &tasks)
		return slices.ContainsFunc(tasks.Tasks, func(found AgentTask) bool { return found.ID == task.ID && found.Note == "Verified preview" })
	})
	ask := agentapi.AskTask{TaskID: task.ID, Question: "Which preview was checked?"}
	var q agentapi.TaskQuestion
	mcpCall(t, b, "ask_task", ask, &q)
	mcpCall(t, b, "ask_task", ask, nil)
	answer := agentapi.AnswerTask{QuestionID: q.ID, Answer: "Frame 12"}
	rejectedTool(t, b, "answer_task_question", answer)
	var inbox agentapi.TaskQuestions
	awaitPeer(t, "question on the task's originating PC", func() bool {
		mcpCall(t, a, "list_task_questions", agentapi.QuestionFilter{Inbox: true}, &inbox)
		return len(inbox.Questions) == 1 && inbox.Questions[0].ID == q.ID && inbox.Questions[0].Answer == nil
	})
	mcpCall(t, a, "answer_task_question", answer, nil)
	mcpCall(t, a, "answer_task_question", answer, nil)
	answer.Answer = "Different result"
	rejectedTool(t, a, "answer_task_question", answer)
	mcpCall(t, a, "list_task_questions", agentapi.QuestionFilter{Inbox: true}, &inbox)
	if len(inbox.Questions) != 0 {
		t.Fatal("answered question still in inbox")
	}
	awaitPeer(t, "answer on the asking PC", func() bool {
		mcpCall(t, b, "list_task_questions", agentapi.QuestionFilter{TaskID: task.ID}, &inbox)
		return len(inbox.Questions) == 1 && inbox.Questions[0].Answer != nil && inbox.Questions[0].Answer.Text == "Frame 12"
	})
	verifyResidentPeers(t, host, guest, a, b, job.ID, task.ID)
	verifyPeerCompletionCheck(t, host, guest, hostProjectID, bDir, a, b)
}
