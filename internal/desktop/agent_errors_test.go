package desktop

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEveryAgentErrorHasAText(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`writeAgentError\(w, [\w.]+, "(\w+)"\)|workspaceError\{[\w.]+, "(\w+)"\}|(?:failure :?|secretFailure )= "(\w+)"|return "(secret_\w+)"|return task, [\w.]+, "(\w+)"`)
	codes := 0
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range pattern.FindAllStringSubmatch(string(source), -1) {
			codes++
			if code := strings.Join(match[1:], ""); agentErrors[code] == "" {
				t.Errorf("%s: no text for %s", file, code)
			}
		}
	}
	if codes < 50 {
		t.Fatal("the pattern no longer finds the error codes", codes)
	}
}

func TestRefusalsSayWhatToDo(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Refusals")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	key := strings.Repeat("5", 32)
	var task AgentTask
	mcpCall(t, client, "start_task", map[string]any{"task_key": key, "agent": "Editor", "title": "Fix paths", "paths": []string{"src"}}, &task)
	var many []string
	for i := range 33 {
		many = append(many, fmt.Sprintf("src/%d.go", i))
	}
	for _, tc := range []struct {
		tool, want string
		args       map[string]any
	}{
		{"update_task", "up to 32 changed_paths", map[string]any{"task_key": key, "note": "Moved", "checkpoint": map[string]any{"changed_paths": many}}},
		{"update_task", "note of 1 to 2048", map[string]any{"task_key": key, "note": " "}},
		{"update_task", "public ID of a task", map[string]any{"task_key": task.ID, "note": "Moved"}},
		{"complete_task", "public ID of a task", map[string]any{"task_key": task.ID, "revision": 1, "note": "Moved"}},
		{"complete_task", "has not been registered", map[string]any{"task_key": strings.Repeat("6", 32), "note": "Moved"}},
		{"check_work_scope", "relative to the working directory", map[string]any{"paths": []string{"../other"}}},
		{"check_work_scope", "conflict_offset of 0 or more", map[string]any{"paths": []string{"src"}, "conflict_offset": -1}},
	} {
		result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Fatal(tc.tool, err)
		}
		if text := result.Content[0].(*mcp.TextContent).Text; !result.IsError || !strings.Contains(text, tc.want) {
			t.Errorf("%s: %q, want %q", tc.tool, text, tc.want)
		}
	}
	if runtime.GOOS == "windows" {
		mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "Moved", "checkpoint": map[string]any{"changed_paths": []string{`src\main.go`}}}, &task)
		if len(task.Checkpoint.ChangedPaths) != 1 || task.Checkpoint.ChangedPaths[0] != "src/main.go" {
			t.Fatal(task.Checkpoint)
		}
	}
}

func TestUnknownRoutesAreNotAPermissionProblem(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Routes")
	base := "/api/v1/projects/" + entry.ID
	var problem struct{ Error, Message string }
	for _, token := range []string{"test-token", "manage-token"} {
		for method, path := range map[string]string{"POST": base + "/folders/" + entry.ID + "-01/tasks/future_tool", "DELETE": base} {
			credentialRequest(t, d, token, method, path, struct{}{}, 404, &problem)
			if problem.Error != "unknown_route" || !strings.Contains(problem.Message, "restart") {
				t.Fatal(method, path, problem)
			}
		}
	}
	taskRequest(t, d, "GET", base, nil, 403, &problem)
	if problem.Error != "management_token_required" {
		t.Fatal(problem)
	}
}

func TestAgentsReadEnglishErrors(t *testing.T) {
	d := testDesktop(t)
	for path, want := range map[string]string{filepath.Join(d.library, "missing"): "A project folder was not found", d.library: "invalid project arguments"} {
		var problem struct{ Error, Message string }
		credentialRequest(t, d, "manage-token", "POST", "/api/v1/projects", agentapi.CreateProject{Name: "New", FolderPaths: []string{path}}, 400, &problem)
		if problem.Error != "project_operation_rejected" || !strings.Contains(problem.Message, want) {
			t.Fatal(problem)
		}
	}
	entry := registerAgentProject(t, d, "Errors")
	for want, in := range map[string]agentapi.CompleteLocalTask{
		"has no task with this ID": {TaskID: strings.Repeat("d", 32), Revision: 1, Note: "Verified"},
		"a verified result":        {TaskID: strings.Repeat("d", 32), Revision: 1},
	} {
		var problem struct{ Error, Message string }
		credentialRequest(t, d, "manage-token", "POST", "/api/v1/projects/"+entry.ID+"/tasks/complete", in, 409, &problem)
		if !strings.Contains(problem.Message, want) {
			t.Fatal(problem)
		}
	}
	// The status of a folder keeps the text of a problem without its error.
	for _, problem := range []error{errFolderMissing, errFolderReplaced, errFolderUnmarked} {
		if text := agentMessage(errors.New(problem.Error())); strings.HasPrefix(text, "Syncworking reports in Korean") {
			t.Fatal(text)
		}
	}
	// Texts without a translation are marked, so an agent does not repeat them as they are.
	if text := agentMessage(errors.New("연결 코드가 올바르지 않습니다")); !strings.HasPrefix(text, "Syncworking reports in Korean: ") {
		t.Fatal(text)
	}
	if text := agentMessage(errors.New("invalid project arguments")); text != "invalid project arguments" {
		t.Fatal(text)
	}
}

func TestStatusAnswersCarryACode(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Status")
	folder := entry.Project.Folders[0]
	client := mcpSession(t, d, folder.Path)
	key := strings.Repeat("8", 32)
	var task AgentTask
	mcpCall(t, client, "start_task", map[string]any{"task_key": key, "agent": "Editor", "title": "Draft"}, &task)
	mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "Outline done"}, &task)
	ws, problem := d.resolveTaskWorkspace(folder.Path)
	if problem != nil {
		t.Fatal(problem)
	}
	receiver := folderReceiver{desktop: d}
	ask := func(question string) agentapi.TaskQuestion {
		t.Helper()
		in := agentapi.AskTask{TaskID: task.ID, Question: question, Kind: "status"}
		asked, err := d.askTask(entry, folder.ID, in)
		if err != nil || asked.Answer != nil {
			t.Fatal("the answer to an earlier report is repeated", asked, err)
		}
		if err := receiver.answer(t.Context(), ws, asked); err != nil {
			t.Fatal(err)
		}
		q, err := d.askTask(entry, folder.ID, in)
		if err != nil || q.ID != asked.ID || q.Answer == nil {
			t.Fatal("a retry is another question", q, err)
		}
		return q
	}
	q := ask("State?")
	answer := q.Answer
	if q.Code != "" || answer.Code != "last_report" || answer.Report.Status != "working" || answer.Report.Note != "Outline done" || !answer.Report.UpdatedAt.Equal(task.UpdatedAt) ||
		!strings.Contains(answer.Text, "Outline done") {
		t.Fatal(answer)
	}
	if q = ask(""); q.Code != "last_report" || q.Question == "" || q.Answer.Code != "last_report" {
		t.Fatal("standard question", q)
	}
	r := httptest.NewRequest("POST", "/api/v1/projects/"+entry.ID+"/folders/"+folder.ID+"/tasks/turn-ended?workspace="+url.QueryEscape(folder.Path),
		strings.NewReader(fmt.Sprintf(`{"revision":%d}`, task.Revision)))
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set("X-Syncworking-Task-Key", key)
	w := httptest.NewRecorder()
	d.agentHandler("test-token", "manage-token").ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	for _, question := range []string{"State?", ""} {
		if q = ask(question); q.Answer.Code != "report_awaited" {
			t.Fatal(q)
		}
	}
}
