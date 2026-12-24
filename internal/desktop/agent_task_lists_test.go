package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func storeTask(t *testing.T, d *Desktop, entry projects.Entry, task AgentTask) {
	t.Helper()
	if err := manifest.Write(filepath.Join(d.projectManifestDir(entry), "task-"+task.ID+".json"), task); err != nil {
		t.Fatal(err)
	}
}

func storedTask(t *testing.T, d *Desktop, entry projects.Entry, id string) AgentTask {
	t.Helper()
	task, err := d.scopedTask(entry, "", id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestListsStartWithOpenWork(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "History")
	folder := entry.Project.Folders[0]
	client, manager := mcpSession(t, d, folder.Path), mcpSession(t, d, t.TempDir(), "-manage")
	var started TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Editor", "title": "Open"}, &started)
	open := storedTask(t, d, entry, started.ID)
	now := time.Now().UTC()
	open.UpdatedAt = now.Add(-2 * time.Hour)
	storeTask(t, d, entry, open)
	var question agentapi.TaskQuestion
	mcpCall(t, client, "ask_task", agentapi.AskTask{TaskID: open.ID, Question: "Which check passed?"}, &question)
	const finished = 40
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	for n := range finished {
		task := open
		task.ID, task.Status, task.Note, task.Revision, task.UpdatedAt = id(n), "completed", "Done", 2, now.Add(-time.Duration(n+1)*time.Minute)
		storeTask(t, d, entry, task)
		q, err := d.askTask(entry, folder.ID, agentapi.AskTask{TaskID: task.ID, Kind: "completion"})
		if err != nil || q.Answer == nil || q.Answer.Outcome != "completed" {
			t.Fatal(q, err)
		}
	}

	var list struct {
		Tasks         []AgentTask
		Offset, Total int
	}
	mcpCall(t, client, "list_tasks", map[string]any{}, &list)
	if len(list.Tasks) != 30 || list.Total != finished+1 || list.Tasks[0].ID != open.ID || list.Tasks[1].ID != id(0) {
		t.Fatal("first page", len(list.Tasks), list.Total, list.Tasks[0].ID)
	}
	mcpCall(t, client, "list_tasks", map[string]any{"status": "completed", "limit": 5, "offset": 38}, &list)
	if len(list.Tasks) != 2 || list.Offset != 38 || list.Total != finished || list.Tasks[1].ID != id(39) {
		t.Fatal("last page", list)
	}
	mcpCall(t, manager, "list_project_tasks", map[string]any{"project_id": entry.ID, "limit": 1, "offset": 100}, &list)
	if len(list.Tasks) != 0 || list.Offset != finished+1 || list.Total != finished+1 {
		t.Fatal("past the end", list)
	}
	for _, page := range []map[string]any{{"limit": 501}, {"limit": -1}, {"offset": -1}} {
		for _, tool := range []string{"list_tasks", "list_task_questions"} {
			if message := rejectedTool(t, client, tool, page); !strings.Contains(message, "limit from 1 to 500") {
				t.Fatal(tool, page, message)
			}
		}
	}
	var asked agentapi.TaskQuestions
	mcpCall(t, client, "list_task_questions", map[string]any{"limit": 2}, &asked)
	if len(asked.Questions) != 2 || asked.Total != finished+1 || asked.Questions[0].ID != question.ID || asked.Questions[1].Answer == nil {
		t.Fatal("questions", asked)
	}

	// The window combines tasks and handoffs. The newest entry is a handoff.
	key := strings.Repeat("b", 32)
	var worker handoff.Worker
	mcpCall(t, client, "advertise_worker", handoff.Advertise{WorkerKey: key, Agent: "B", Capabilities: "CPU", Available: true}, &worker)
	putFixture(t, filepath.Join(folder.Path, "scene"), "v1")
	var jobs [2]handoff.Job
	for i := range jobs {
		mcpCall(t, client, "request_handoff", handoff.Request{RequestKey: strings.Repeat(fmt.Sprint(i), 32), WorkerID: worker.ID, Agent: "A", Title: "Render",
			Instructions: "Return a preview", Requirements: "CPU", InputPaths: []string{"scene"}, OutputPaths: []string{fmt.Sprint("frame", i)}}, &jobs[i])
	}
	mcpCall(t, client, "report_handoff", handoff.Progress{ID: jobs[0].ID, WorkerKey: key, Status: "declined", Note: "No capacity"}, nil)
	// What ended during the last day all belongs to the rows, however few are asked for.
	work, err := d.ProjectWork(entry.ID, 3)
	if err != nil || work.Finished != finished+1 || len(work.Tasks) != finished+1 || work.Tasks[0].ID != open.ID ||
		len(work.Handoffs) != 2 || work.Handoffs[0].ID != jobs[1].ID || work.Handoffs[1].ID != jobs[0].ID || work.Handoffs[0].FolderID != folder.ID {
		t.Fatalf("window rows of today: %+v, %v", work, err)
	}
	for n := range finished {
		task := storedTask(t, d, entry, id(n))
		task.UpdatedAt = task.UpdatedAt.Add(-24 * time.Hour)
		storeTask(t, d, entry, task)
	}
	if work, err = d.ProjectWork(entry.ID, 3); err != nil || work.Finished != finished+1 || len(work.Tasks) != 3 || work.Tasks[2].ID != id(1) || len(work.Handoffs) != 2 {
		t.Fatalf("window rows: %+v, %v", work, err)
	}
	if work, err = d.ProjectWork(entry.ID, 0); err != nil || work.Finished != finished+1 || len(work.Tasks) != 1 || len(work.Handoffs) != 2 {
		t.Fatalf("open work and what failed today: %+v, %v", work, err)
	}
	var shared struct {
		Handoffs []handoff.Summary
		Total    int
	}
	mcpCall(t, manager, "list_project_handoffs", map[string]any{"project_id": entry.ID, "limit": 1}, &shared)
	if len(shared.Handoffs) != 1 || shared.Total != 2 || shared.Handoffs[0].ID != jobs[1].ID || !shared.Handoffs[0].CanCancel {
		t.Fatal("handoffs", shared)
	}
	// Without a copy of the folder, this PC can still read about the work.
	entry.Project.Folders[0].Path = ""
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	if rows, err := d.ProjectHandoffs(entry.ID); err != nil || len(rows) != 2 || rows[0].FolderID != folder.ID || rows[0].CanCancel {
		t.Fatal("handoffs of a folder without a path", rows, err)
	}
}

func TestInboxDropsSettledNotices(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Inbox")
	folder, dir := entry.Project.Folders[0], d.projectManifestDir(entry)
	client := mcpSession(t, d, folder.Path)
	ws, problem := d.resolveTaskWorkspace(folder.Path)
	if problem != nil {
		t.Fatal(problem)
	}
	expect := func(step string, kinds ...string) {
		t.Helper()
		inbox, err := d.folderInbox(t.Context(), ws)
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, notice := range inbox.Notices {
			found = append(found, notice.Kind)
		}
		if !slices.Equal(found, kinds) {
			t.Fatalf("%s: inbox holds %q, want %q", step, found, kinds)
		}
	}
	var task TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Editor", "title": "Check"}, &task)
	check := agentapi.AskTask{TaskID: task.ID, Kind: "completion"}
	q, err := d.askAtRevision(entry, folder.ID, check, 1)
	if err != nil || !q.Automatic {
		t.Fatal(q, err)
	}
	// v1.0.13 leaves out the mark, but asks by itself all the same.
	unmarked, _, err := readQuestion(dir, q.ID)
	unmarked.Automatic = false
	if err = errors.Join(err, manifest.Write(filepath.Join(dir, "question-"+q.ID+".json"), unmarked)); err != nil {
		t.Fatal(err)
	}
	expect("open check", "question")
	mcpCall(t, client, "answer_task_question", agentapi.AnswerTask{QuestionID: q.ID, Answer: "Checked the result", Outcome: "completed", TaskRevision: 1}, nil)
	expect("answer to an automatic check")
	// The same check now belongs to an agent that waits for its answer.
	q = agentapi.TaskQuestion{}
	mcpCall(t, client, "ask_task", check, &q)
	if q.Automatic || q.Answer == nil {
		t.Fatal(q)
	}
	expect("answer to an agent", "answer")

	key := strings.Repeat("b", 32)
	var worker handoff.Worker
	mcpCall(t, client, "advertise_worker", handoff.Advertise{WorkerKey: key, Agent: "B", Capabilities: "CPU", Available: true}, &worker)
	putFixture(t, filepath.Join(folder.Path, "scene"), "v1")
	var job handoff.Job
	mcpCall(t, client, "request_handoff", handoff.Request{RequestKey: key, WorkerID: worker.ID, Agent: "A", Title: "Render", Instructions: "Return a preview",
		Requirements: "CPU", InputPaths: []string{"scene"}, OutputPaths: []string{"frame"}}, &job)
	mcpCall(t, client, "report_handoff", handoff.Progress{ID: job.ID, WorkerKey: key, Status: "declined", Note: "No capacity"}, nil)
	expect("recent results", "handoff", "answer")

	// Move every time stamp of these records back.
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	times := regexp.MustCompile(`"\d{4}-\d\d-\d\dT[^"]*"`)
	past := []byte(`"` + time.Now().UTC().Add(-73*time.Hour).Format(time.RFC3339Nano) + `"`)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, times.ReplaceAll(data, past), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expect("old results")
}

func TestManagerClosesUnconfirmedTask(t *testing.T) {
	owner := &Desktop{root: t.TempDir(), library: t.TempDir()}
	manager := &Desktop{root: t.TempDir(), library: owner.library}
	member := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, owner, "Reports")
	guest := entry
	guest.Role = "guest"
	if err := member.registry().Save(guest); err != nil {
		t.Fatal(err)
	}
	client := mcpSession(t, owner, entry.Project.Folders[0].Path)
	key := strings.Repeat("c", 32)
	var started TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": key, "agent": "Editor", "title": "Old assignment", "paths": []string{"guide.md"}}, &started)
	sync := func(from, to *Desktop, target projects.Entry) {
		t.Helper()
		source, copied := from.projectManifestDir(entry), to.projectManifestDir(target)
		if err := os.MkdirAll(copied, 0700); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(source)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			data, err := os.ReadFile(filepath.Join(source, file.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(copied, file.Name()), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	row := func(d *Desktop) ProjectTask {
		t.Helper()
		rows, err := d.ProjectTasks(entry.ID)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		return rows[0]
	}
	sync(owner, manager, entry)
	if row(manager).CanClose || manager.CloseProjectTask(entry.ID, started.ID, 1) != errTaskChanged {
		t.Fatal("the manager can close a task that its PC still works on")
	}
	if _, err := manager.askTask(entry, "", agentapi.AskTask{TaskID: started.ID, Kind: "completion"}); err != nil {
		t.Fatal(err)
	}
	mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "Outlined"}, nil)

	task := storedTask(t, owner, entry, started.ID)
	task.UpdatedAt = time.Now().UTC().Add(-25 * time.Hour)
	storeTask(t, owner, entry, task)
	sync(owner, manager, entry)
	sync(owner, member, guest)
	q, err := manager.askTask(entry, "", agentapi.AskTask{TaskID: task.ID, Kind: "completion"})
	if err != nil || q.Answer != nil {
		t.Fatal(q, err)
	}
	if !row(manager).CanClose || row(owner).CanClose || row(member).CanClose {
		t.Fatal("another PC than the manager's offers to close the task")
	}
	if member.CloseProjectTask(entry.ID, task.ID, 2) != errTaskChanged || manager.CloseProjectTask(entry.ID, task.ID, 1) != errTaskChanged {
		t.Fatal("closed by a member or at another revision")
	}
	if err := manager.CloseProjectTask(entry.ID, strings.Repeat("d", 32), 1); err != errTaskMissing {
		t.Fatal(err)
	}
	if err := manager.CloseProjectTask(entry.ID, task.ID, 2); err != nil {
		t.Fatal(err)
	}
	closed := row(manager)
	if closed.Status != "completed" || closed.NeedsConfirmation || closed.CanClose || closed.Revision != 2 || closed.CompletionReview == nil || closed.CompletionReview.Outcome != "closed" ||
		closed.CompletionReview.Code != "completion_closed" || len(closed.Questions) != 1 || closed.Questions[0].Answer == nil || closed.Questions[0].Answer.Outcome != "closed" {
		t.Fatalf("closed task: %+v", closed)
	}
	if q, err = manager.askTask(entry, "", agentapi.AskTask{TaskID: task.ID, Kind: "completion"}); err != nil || q.Answer == nil || q.Answer.Outcome != "closed" {
		t.Fatal("a new check waits for a PC that is gone", q, err)
	}
	if stored := storedTask(t, manager, entry, task.ID); stored != task {
		t.Fatal("the manager changed another PC's record", stored)
	}

	// Its own PC returns. An answer and a new report both open the task again.
	sync(manager, owner, entry)
	if got := row(owner); got.Status != "completed" || got.CanComplete {
		t.Fatalf("closed task on its own PC: %+v", got)
	}
	if work, err := (&folderReceiver{desktop: owner}).completionWork(t.Context(), entry); err != nil || len(work) != 0 {
		t.Fatal("a closed task is checked again", len(work), err)
	}
	if _, err := owner.answerTask(entry, "", agentapi.AnswerTask{QuestionID: q.ID, Answer: "Drafting", Outcome: "working", TaskRevision: 2}); err != nil {
		t.Fatal(err)
	}
	if got := row(owner); got.Status != "working" || got.NeedsConfirmation {
		t.Fatalf("confirmed task stays closed: %+v", got)
	}
	mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "Reviewing"}, nil)
	sync(owner, manager, entry)
	if got := row(manager); got.Status != "working" || got.Revision != 3 || got.CanClose {
		t.Fatalf("reported task stays closed: %+v", got)
	}
}

func TestStartTaskResumesClosedWork(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Resume")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	start := map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Editor", "title": "Edit docs", "paths": []string{"docs"}}
	var started TaskReport
	mcpCall(t, client, "start_task", start, &started)
	task := storedTask(t, d, entry, started.ID)
	task.UpdatedAt = time.Now().UTC().Add(-25 * time.Hour)
	storeTask(t, d, entry, task)
	closure := taskClosure{TaskID: task.ID, TaskAnswer: agentapi.TaskAnswer{Outcome: "closed", TaskRevision: task.Revision, AnsweredAt: time.Now().UTC(), Text: "Closed"}}
	if err := manifest.Write(filepath.Join(d.projectManifestDir(entry), "closure-"+task.ID+".json"), closure); err != nil {
		t.Fatal(err)
	}
	claims := func() int {
		t.Helper()
		var scope agentapi.ScopeResult
		mcpCall(t, client, "check_work_scope", agentapi.CheckScope{Paths: []string{"docs/guide.md"}}, &scope)
		return len(scope.Overlaps)
	}
	if claims() != 0 {
		t.Fatal("a closed task still claims its paths")
	}
	for range 2 {
		var resumed TaskReport
		mcpCall(t, client, "start_task", start, &resumed)
		if resumed.Status != "working" || resumed.NeedsConfirmation || resumed.Revision != 2 || claims() != 1 {
			t.Fatalf("resumed task: %+v", resumed)
		}
	}
}

// The window finds the device of a task by its name.
func TestTaskFollowsTheNameOfItsPC(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), nearby: &nearbyDiscovery{self: NearbyDevice{Name: "Old name"}}}
	entry := registerAgentProject(t, d, "Renamed")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	key := strings.Repeat("a", 32)
	mcpCall(t, client, "start_task", map[string]any{"task_key": key, "agent": "Editor", "title": "Draft"}, nil)
	d.nearby.mu.Lock()
	d.nearby.self.Name = "New name"
	d.nearby.mu.Unlock()
	for _, name := range []string{"Old name", "New name"} {
		if tasks, err := d.ProjectTasks(entry.ID); err != nil || len(tasks) != 1 || tasks[0].Device != name {
			t.Fatalf("want a task of %s: %+v %v", name, tasks, err)
		}
		mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "Half done"}, nil)
	}
}

func TestDamagedTaskCanBeRegisteredAgain(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Damaged")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	start := map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Editor", "title": "Draft"}
	var task, again TaskReport
	mcpCall(t, client, "start_task", start, &task)
	path := filepath.Join(d.projectManifestDir(entry), "task-"+task.ID+".json")
	for _, damaged := range [][]byte{nil, bytes.Repeat([]byte{0}, 200), []byte(`{"id":"` + task.ID + `"}`)} {
		if err := os.WriteFile(path, damaged, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := d.CompleteProjectTask(entry.ID, task.ID, 1, "Verified"); err != errTaskMissing {
			t.Fatalf("%q: %v", damaged, err)
		}
		mcpCall(t, client, "start_task", start, &again)
		if again.ID != task.ID || again.Revision != 1 || again.Title != "Draft" {
			t.Fatalf("%q: %+v", damaged, again)
		}
	}
}

func TestDamagedAnswerCanBeReplaced(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Answers")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	var task TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Editor", "title": "Draft"}, &task)
	ask := agentapi.AskTask{TaskID: task.ID, Question: "Which check passed?"}
	var q agentapi.TaskQuestion
	mcpCall(t, client, "ask_task", ask, &q)
	path := filepath.Join(d.projectManifestDir(entry), "answer-"+q.ID+".json")
	foreign, err := json.Marshal(storedAnswer{QuestionID: q.ID, Writer: strings.Repeat("9", 32), TaskAnswer: agentapi.TaskAnswer{Text: "None", AnsweredAt: time.Now().UTC()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, damaged := range [][]byte{nil, bytes.Repeat([]byte{0}, 200), []byte(`{"question_id":"` + q.ID + `"}`), foreign} {
		if err := os.WriteFile(path, damaged, 0600); err != nil {
			t.Fatal(err)
		}
		var asked agentapi.TaskQuestions
		mcpCall(t, client, "list_task_questions", agentapi.QuestionFilter{Inbox: true}, &asked)
		if len(asked.Questions) != 1 || asked.Questions[0].Answer != nil {
			t.Fatalf("%q hides the question: %+v", damaged, asked)
		}
		q.Answer = nil
		mcpCall(t, client, "ask_task", ask, &q)
		if q.Answer != nil {
			t.Fatal(q)
		}
		mcpCall(t, client, "answer_task_question", agentapi.AnswerTask{QuestionID: q.ID, Answer: "The preview passed"}, nil)
		mcpCall(t, client, "ask_task", ask, &q)
		if q.Answer == nil || q.Answer.Text != "The preview passed" {
			t.Fatalf("%q was not replaced: %+v", damaged, q)
		}
	}
}

// ProjectTasks and ProjectHandoffs are the two parts of ProjectWork with its 30
// newest finished entries.
func (d *Desktop) ProjectTasks(id string) ([]ProjectTask, error) {
	work, err := d.ProjectWork(id, 30)
	return work.Tasks, err
}

func (d *Desktop) ProjectHandoffs(id string) ([]handoff.Summary, error) {
	work, err := d.ProjectWork(id, 30)
	return work.Handoffs, err
}
