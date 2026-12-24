package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestTaskReportingHooks(t *testing.T) {
	t.Setenv("AI_AGENT", "") // Claude Code may run this test.
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			d := &Desktop{root: t.TempDir(), library: t.TempDir()}
			entry := registerAgentProject(t, d, "Hooks")
			workspace := entry.Project.Folders[0].Path
			state, port := mcpTestAPI(t, d)
			session := mcpSession(t, d, workspace)
			event := map[string]any{"cwd": workspace, "session_id": "session-1", "prompt": "private prompt content", "last_assistant_message": "private response content"}
			if client == "codex" {
				event["turn_id"] = "turn-1"
			}
			run := func(name, tool string) string {
				t.Helper()
				event["hook_event_name"], event["tool_name"] = name, tool
				input, err := json.Marshal(event)
				if err != nil {
					t.Fatal(err)
				}
				cmd := mcpTestCommand(t, state, port, workspace, "-task-hook", client)
				cmd.Stdin = bytes.NewReader(input)
				out, err := cmd.Output()
				if err != nil || !json.Valid(out) {
					t.Fatal(name, string(out), err)
				}
				return strings.TrimSpace(string(out))
			}
			keyPattern := regexp.MustCompile(`[0-9a-f]{32}`)
			onboarding := run("UserPromptSubmit", "")
			if !strings.Contains(onboarding, "compare_workspace_conflict") {
				t.Fatal("prompt hook omitted conflict review guidance")
			}
			key := keyPattern.FindString(onboarding)
			if key == "" || run("Stop", "") != "{}" {
				t.Fatal("a prompt without shared work created a report")
			}
			run("PreToolUse", "Write")
			run("PreToolUse", "Write")
			rows, err := d.ProjectTasks(entry.ID)
			if err != nil || len(rows) != 1 || rows[0].Status != "working" || rows[0].Revision != 1 || !rows[0].CanComplete {
				t.Fatal("missing or duplicate fallback report", rows, err)
			}
			start := map[string]any{"task_key": key, "agent": "Editor", "title": "Named assignment", "paths": []string{"notes.md"}}
			mcpCall(t, session, "start_task", start, nil)
			mcpCall(t, session, "start_task", start, nil)
			rows, err = d.ProjectTasks(entry.ID)
			if err != nil || len(rows) != 1 || rows[0].Title != "Named assignment" || rows[0].Scope != "notes.md" || rows[0].Revision != 2 || rows[0].Provisional {
				t.Fatal("late start did not refine the original report", rows, err)
			}
			if out := run("Stop", ""); !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, key) {
				t.Fatal("missed completion was not detected", out)
			}
			rows, err = d.ProjectTasks(entry.ID)
			if err != nil || len(rows) != 1 || !rows[0].AwaitingReport || !rows[0].NeedsConfirmation || rows[0].Revision != 2 {
				t.Fatal("ended turn still appears active", rows, err)
			}
			event["stop_hook_active"] = true
			if run("Stop", "") != "{}" {
				t.Fatal("repeated stop continuation")
			}
			delete(event, "stop_hook_active")
			mcpCall(t, session, "complete_task", map[string]any{"task_key": key, "note": "Verified the result"}, nil)
			rows, err = d.ProjectTasks(entry.ID)
			if err != nil || len(rows) != 1 || rows[0].Status != "completed" || rows[0].AwaitingReport || rows[0].NeedsConfirmation {
				t.Fatal("completion still needs confirmation", rows, err)
			}
			if run("Stop", "") != "{}" {
				t.Fatal("completed assignment continued")
			}
			data, err := os.ReadFile(filepath.Join(d.projectManifestDir(entry), "task-"+rows[0].ID+".json"))
			if err != nil || bytes.Contains(data, []byte(key)) || bytes.Contains(data, []byte("private ")) {
				t.Fatal("unexpected shared task contents", err)
			}
			event["turn_id"] = "turn-2"
			if client == "claude" {
				delete(event, "turn_id")
			}
			if next := keyPattern.FindString(run("UserPromptSubmit", "")); next == key || next == "" {
				t.Fatal("a new assignment reused the completed key")
			}
			const explicitKey = "ABCDEF00-0000-4000-9000-111111111111"
			mcpCall(t, session, "start_task", map[string]any{"task_key": explicitKey, "agent": "Editor", "title": "Second assignment"}, nil)
			event["tool_input"] = map[string]string{"task_key": explicitKey}
			run("PostToolUse", "mcp__syncworking__start_task")
			run("PreToolUse", "Bash")
			rows, err = d.ProjectTasks(entry.ID)
			if err != nil || len(rows) != 2 || rows[0].Title != "Second assignment" || rows[0].Scope != "." {
				t.Fatal("manual start and edit hook disagreed", rows, err)
			}
			if out := run("Stop", ""); !strings.Contains(out, strings.ToLower(strings.ReplaceAll(explicitKey, "-", ""))) {
				t.Fatal("stop hook lost the explicit assignment")
			}
			otherKey := strings.Repeat("d", 32)
			mcpCall(t, session, "start_task", map[string]any{"task_key": otherKey, "agent": "Editor", "title": "Parallel check"}, nil)
			event["tool_input"] = map[string]string{"task_key": otherKey}
			run("PostToolUse", "mcp__syncworking__start_task")
			mcpCall(t, session, "complete_task", map[string]any{"task_key": otherKey, "note": "Checked"}, nil)
			run("PostToolUse", "mcp__syncworking__complete_task")
			out := run("Stop", "")
			if !strings.Contains(out, strings.ToLower(strings.ReplaceAll(explicitKey, "-", ""))) || strings.Contains(out, otherKey) {
				t.Fatal("completing a second task hid the first unfinished assignment")
			}
			if client == "codex" {
				event["turn_id"] = "new-turn"
			}
			out = run("UserPromptSubmit", "")
			if !strings.Contains(out, strings.ToLower(strings.ReplaceAll(explicitKey, "-", ""))) || strings.Contains(out, otherKey) {
				t.Fatal("new turn did not recover just its open assignment", out)
			}
		})
	}
}

func TestUnconfirmedTaskRecovery(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Reports")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	key := strings.Repeat("c", 32)
	var task AgentTask
	mcpCall(t, client, "start_task", map[string]any{"task_key": key, "agent": "Editor", "title": "Old assignment"}, &task)
	task, found, err := readAgentTask(d.projectManifestDir(entry), entry.Project.ID, task.ID)
	if err != nil || !found {
		t.Fatal("missing stored task", err)
	}
	task.UpdatedAt = time.Now().UTC().Add(-25 * time.Hour)
	task.CreatedAt = task.UpdatedAt
	if err := manifest.Write(filepath.Join(d.projectManifestDir(entry), "task-"+task.ID+".json"), task); err != nil {
		t.Fatal(err)
	}
	peer := &Desktop{root: t.TempDir(), library: d.library}
	if err := os.CopyFS(peer.projectManifestDir(entry), os.DirFS(d.projectManifestDir(entry))); err != nil {
		t.Fatal(err)
	}
	rows, err := peer.ProjectTasks(entry.ID)
	if err != nil || len(rows) != 1 || !rows[0].NeedsConfirmation || rows[0].CanComplete || rows[0].Status != "working" {
		t.Fatal(rows, err)
	}
	if _, err := peer.CompleteProjectTask(entry.ID, task.ID, 1, "Closed"); err == nil {
		t.Fatal("a peer closed the original report")
	}
	mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "Reviewing"}, nil)
	rows, err = d.ProjectTasks(entry.ID)
	if err != nil || len(rows) != 1 || rows[0].NeedsConfirmation || !rows[0].CanComplete {
		t.Fatal(rows, err)
	}
	if _, err := d.CompleteProjectTask(entry.ID, task.ID, 1, "Closed"); err == nil {
		t.Fatal("a stale dialog overwrote later progress")
	}
	for range 2 {
		if _, err := d.CompleteProjectTask(entry.ID, task.ID, 2, "Confirmed on this PC"); err != nil {
			t.Fatal(err)
		}
	}
	rows, err = d.ProjectTasks(entry.ID)
	if err != nil || len(rows) != 1 || rows[0].Status != "completed" || rows[0].Revision != 3 || rows[0].CanComplete {
		t.Fatal(rows, err)
	}
}

func TestRepeatedReportIsNews(t *testing.T) {
	task := AgentTask{UpdatedAt: time.Now().Add(-25 * time.Hour), taskUpdate: taskUpdate{Revision: 4, Status: "working", Note: "Migration still running"}}
	again := task.taskUpdate
	if changed, err := task.applyUpdate(again); err != nil || !changed || task.Revision != 5 || task.report(time.Now()).NeedsConfirmation {
		t.Fatal("an equal daily report did not confirm the work", changed, err, task.Revision)
	}
	if changed, err := task.applyUpdate(again); err != nil || changed {
		t.Fatal("a repeated request was recorded twice", changed, err)
	}
	if _, err := task.applyUpdate(taskUpdate{Revision: 4, Status: "working", Note: "Another note"}); !errors.Is(err, errTaskChanged) {
		t.Fatal("a stale report replaced a newer one", err)
	}
	for i, revision := range []uint64{5, 5, 6} {
		if changed, err := task.applyUpdate(taskUpdate{Revision: revision, Status: "completed", Note: "Migrated"}); err != nil || changed != (i == 0) {
			t.Fatal("completion is not repeatable", revision, changed, err)
		}
	}
}

// The task hook names no assignment. Its report ends without any question.
func TestPlaceholderEndsWithItsTurn(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Placeholders")
	folder := entry.Project.Folders[0]
	ws, problem := d.resolveTaskWorkspace(folder.Path)
	if problem != nil {
		t.Fatal(problem)
	}
	start := taskAssignment{taskStart: taskStart{"Codex", "Work in shared folder", "."}, FolderID: folder.ID, Provisional: true}
	path := func(id string) string { return filepath.Join(d.projectManifestDir(entry), "task-"+id+".json") }
	register := func(id string, change func(*AgentTask)) {
		t.Helper()
		task, _, code := d.changeTask(entry, ws, id, start, taskUpdate{})
		if code == "" {
			task, _, code = d.changeTask(entry, ws, id, taskAssignment{}, taskUpdate{Revision: 1})
		}
		if code != "" || !task.AwaitingReport {
			t.Fatal(code)
		}
		change(&task)
		if err := manifest.Write(path(id), task); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-31 * time.Minute).UTC()
	ended, recent, described, lost := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32), strings.Repeat("d", 32)
	register(ended, func(t *AgentTask) { t.TurnEndedAt = &past })
	register(recent, func(*AgentTask) {})
	register(described, func(t *AgentTask) { t.TurnEndedAt, t.Note = &past, "Found the cause" })
	register(lost, func(t *AgentTask) {
		t.AwaitingReport, t.TurnEndedAt, t.UpdatedAt = false, nil, time.Now().Add(-25*time.Hour).UTC()
	})
	peer := &Desktop{root: t.TempDir(), library: d.library}
	if err := os.CopyFS(peer.projectManifestDir(entry), os.DirFS(d.projectManifestDir(entry))); err != nil {
		t.Fatal(err)
	}
	if work, err := (&folderReceiver{desktop: peer}).completionWork(t.Context(), entry); err != nil || len(work) != 0 {
		t.Fatal("another PC handles these reports", len(work), err)
	}
	work, err := (&folderReceiver{desktop: d}).completionWork(t.Context(), entry)
	if err != nil || len(work) != 3 {
		t.Fatal(len(work), err)
	}
	for _, item := range work {
		if err := item.run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := d.ProjectTasks(entry.ID)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		checked := row.ID == described
		if (!checked && row.ID != recent) || row.NeedsConfirmation != checked || (len(row.Questions) == 1) != checked {
			t.Fatal("a placeholder asks for attention or stays", row)
		}
	}
}

// Other PCs put the work of a Linux agent under its device, which they find by the
// name that its engine publishes.
func TestLinuxAgentReportsUnderItsDeviceName(t *testing.T) {
	engine := &syncEngine{deviceName: func() string { return "buildhost-22001" }}
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), supervisedGuest: &App{engine: engine}}
	entry := registerAgentProject(t, d, "Names")
	var task AgentTask
	taskRequest(t, d, "PUT", "/api/v1/projects/"+entry.ID+"/tasks/"+strings.Repeat("d", 32), taskStart{"Editor", "Compare the names", "."}, 201, &task)
	if published := engine.localDeviceName(); published != "buildhost-22001" || task.Device != published {
		t.Fatalf("reports as %q, but is listed as %q", task.Device, published)
	}
}

func TestProjectWideTaskQuestions(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), supervisedGuest: &App{engine: &syncEngine{}}}
	entry := registerAgentProject(t, d, "Questions")
	dir := d.projectManifestDir(entry)
	var task AgentTask
	taskRequest(t, d, "PUT", "/api/v1/projects/"+entry.ID+"/tasks/"+strings.Repeat("d", 32), taskStart{"Editor", "Legacy assignment", "."}, 201, &task)
	task.FolderID = "" // Records from before folder-scoped reporting.
	if err := manifest.Write(filepath.Join(dir, "task-"+task.ID+".json"), task); err != nil {
		t.Fatal(err)
	}
	folder := mcpSession(t, d, entry.Project.Folders[0].Path)
	in := agentapi.AskTask{TaskID: task.ID, Question: "Which checks passed?"}
	rejectedTool(t, folder, "ask_task", in)
	manager := mcpSession(t, d, t.TempDir(), "-manage")
	args := map[string]any{"project_id": entry.ID, "task_id": task.ID, "question": in.Question}
	var q agentapi.TaskQuestion
	mcpCall(t, manager, "ask_project_task", args, &q)
	rejectedTool(t, folder, "answer_task_question", agentapi.AnswerTask{QuestionID: q.ID, Answer: "Done"})
	mcpCall(t, manager, "answer_project_task_question", map[string]any{"project_id": entry.ID, "question_id": q.ID, "answer": "All checks passed"}, nil)
	mcpCall(t, manager, "ask_project_task", args, &q)
	if q.Answer == nil || q.Answer.Text != "All checks passed" {
		t.Fatal(q)
	}
	taskRequest(t, d, "POST", "/api/v1/projects/"+entry.ID+"/task-questions/ask_task", in, 403, nil)
	closeArgs := map[string]any{"project_id": entry.ID, "task_id": task.ID, "revision": task.Revision, "note": "Confirmed the results"}
	taskRequest(t, d, "POST", "/api/v1/projects/"+entry.ID+"/tasks/complete", closeArgs, 403, nil)
	mcpCall(t, manager, "complete_local_task", closeArgs, &task)
	if task.Status != "completed" {
		t.Fatal(task)
	}
}
