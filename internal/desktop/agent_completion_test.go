package desktop

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type completionFixture struct {
	d     *Desktop
	entry projects.Entry
	task  AgentTask
	dir   string
}

func TestReviewRequiresIndexedFileVersion(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Local index")
	folder := entry.Project.Folders[0]
	data := []byte("shared notes")
	f := handoff.File{Path: "notes.txt", Bytes: int64(len(data)), SHA256: completionDigest(data)}
	for _, tc := range []struct {
		name, indexedText string
		ignored, want     bool
	}{
		{"current", "shared notes", false, true},
		{"ignored", "shared notes", true, false},
		{"changed", "edited notes", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hash, _ := hex.DecodeString(activityHash([]byte(tc.indexedText), activityBlockSize))
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"local": indexedLocalFile{Name: f.Path, Type: "FILE_INFO_TYPE_FILE", Size: f.Bytes, BlocksHash: hash, Ignored: tc.ignored}})
			}))
			defer api.Close()
			d.sessions = map[string]*App{entry.ID: {engine: &syncEngine{active: &syncSession{project: entry.Project, projectID: entry.Project.ID, url: api.URL, client: api.Client()}}}}
			if got := d.indexedArtifact(entry, folder, f, true); got != tc.want {
				t.Fatalf("index permitted review = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCompletionEvidenceOmitsLocalCredentials(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Evidence")
	folder := entry.Project.Folders[0]
	base := filepath.Join(filepath.Dir(d.projectManifestDir(entry)), "activity-bases")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	const text = "test fixture"
	hash, _ := hex.DecodeString(activityHash([]byte(text), activityBlockSize))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("file")
		json.NewEncoder(w).Encode(map[string]any{"local": indexedLocalFile{Name: name, Type: "FILE_INFO_TYPE_FILE", Size: int64(len(text)), BlocksHash: hash}})
	}))
	defer api.Close()
	d.sessions = map[string]*App{entry.ID: {engine: &syncEngine{active: &syncSession{project: entry.Project, projectID: entry.Project.ID, url: api.URL, client: api.Client()}}}}
	for _, name := range []string{"notes.md", "credentials.json"} {
		putFixture(t, filepath.Join(folder.Path, name), text)
		putFixture(t, filepath.Join(base, activityBaselineName(folder.ID, name)), text)
	}
	task := AgentTask{taskStart: taskStart{Scope: "notes.md\ncredentials.json"}}
	packet := d.completionPacket(completionTarget{entry: entry, folder: folder}, task)
	if packet.FullScope || len(packet.Files) != 1 || packet.Files["notes.md"] != text {
		t.Fatal("incorrect files supplied for automatic review")
	}
}

func newCompletionFixture(t *testing.T, note string) completionFixture {
	t.Helper()
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Completion checks")
	folder := entry.Project.Folders[0]
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/db/file" || r.URL.Query().Get("folder") != folder.ID || r.URL.Query().Get("file") != "guide.md" {
			http.NotFound(w, r)
			return
		}
		data, err := os.ReadFile(filepath.Join(folder.Path, "guide.md"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		hash, _ := hex.DecodeString(activityHash(data, activityBlockSize))
		_ = json.NewEncoder(w).Encode(map[string]any{"local": indexedLocalFile{Name: "guide.md", Type: "FILE_INFO_TYPE_FILE", Size: int64(len(data)), BlocksHash: hash}})
	}))
	t.Cleanup(api.Close)
	d.sessions = map[string]*App{entry.ID: {engine: &syncEngine{active: &syncSession{project: entry.Project, projectID: entry.Project.ID, url: api.URL, client: api.Client()}}}}
	route := "/api/v1/projects/" + entry.ID + "/tasks/" + strings.Repeat("b", 32)
	var task AgentTask
	taskRequest(t, d, "PUT", route, taskStart{Agent: "Editor / Claude", Title: "Publish the approved guide", Scope: "guide.md"}, 201, &task)
	if note != "" {
		taskRequest(t, d, "PATCH", route, taskUpdate{Revision: task.Revision, Status: "working", Note: note}, 200, &task)
	}
	dir := d.projectManifestDir(entry)
	task.FolderID = "" // Old project-wide records are still eligible.
	task.UpdatedAt = time.Now().Add(-time.Hour).UTC()
	task.CreatedAt = task.UpdatedAt
	if err := manifest.Write(filepath.Join(dir, "task-"+task.ID+".json"), task); err != nil {
		t.Fatal(err)
	}
	return completionFixture{d, entry, task, dir}
}

// completionWork runs the same project pass as the receiver, without the
// separate per-folder questions.
func (r *folderReceiver) completionWork(ctx context.Context, entry projects.Entry) ([]incomingWork, error) {
	listing, err := r.desktop.listWork(entry)
	if err != nil {
		return nil, err
	}
	checks, _, err := r.taskWork(ctx, listing)
	return checks, err
}

func (f completionFixture) runChecks(t *testing.T, r *folderReceiver) int {
	t.Helper()
	work, err := r.completionWork(t.Context(), f.entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range work {
		if err = item.run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return len(work)
}

// Simulate the next evidence check of an open task.
func (f completionFixture) makeDue(t *testing.T) {
	t.Helper()
	task, err := f.d.scopedTask(f.entry, "", f.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.CompletionReview != nil {
		task.CompletionReview.AnsweredAt = time.Now().Add(-time.Hour).UTC()
		if err = manifest.Write(filepath.Join(f.dir, "task-"+f.task.ID+".json"), task); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(filepath.Dir(f.dir), "receiver", "completion-"+f.task.ID+".json")
	var a completionAttempt
	if found, err := manifest.Read(path, &a); err != nil || !found {
		t.Fatal(err)
	}
	a.RetryAt = time.Now().Add(-time.Minute)
	data, _ := json.Marshal(a)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func (f completionFixture) row(t *testing.T) ProjectTask {
	t.Helper()
	rows, err := f.d.ProjectTasks(f.entry.ID)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	return rows[0]
}

func TestOwnerAgentClosesConfirmedLegacyTaskOnce(t *testing.T) {
	const result = "Published the approved guide and verified its examples."
	f := newCompletionFixture(t, result)
	calls := 0
	r := &folderReceiver{desktop: f.d, agents: []agentworker.Agent{
		{Name: "codex", Run: func(context.Context, string, any) (string, error) {
			t.Fatal("did not prefer the originating agent family")
			return "", nil
		}},
		{Name: "claude", Run: func(_ context.Context, _ string, data any) (string, error) {
			calls++
			p := data.(completionPacket)
			if p.Report != result || p.Title != f.task.Title {
				t.Fatal("review did not use the task record")
			}
			return `{"outcome":"completed","answer":"Guide and examples verified.","source":"report","quote":"verified its examples"}`, nil
		}},
	}}
	if n := f.runChecks(t, r); n != 1 {
		t.Fatal(n)
	}
	before := f.row(t)
	if len(before.Questions) != 1 || before.Status != "working" || before.Questions[0].TaskRevision != f.task.Revision {
		t.Fatal(before)
	}
	q, err := f.d.askTask(f.entry, "", agentapi.AskTask{Kind: "completion", TaskID: f.task.ID})
	if err != nil || q.ID != before.Questions[0].ID {
		t.Fatal("duplicate check", err)
	}
	// A second requester can have queued the same check while offline.
	otherPC, err := projects.NewChangeID()
	if err != nil {
		t.Fatal(err)
	}
	other := storedQuestion{Writer: otherPC, QuestionMessage: q.QuestionMessage}
	other.ID = completionQuestionID(f.task.ID, otherPC, q.TaskRevision)
	if err := manifest.Write(filepath.Join(f.dir, "question-"+other.ID+".json"), other); err != nil {
		t.Fatal(err)
	}
	f.runChecks(t, r)
	after := f.row(t)
	if calls != 1 || after.Status != "completed" || after.Revision != f.task.Revision+1 || after.Note != "Guide and examples verified." || after.Questions[0].Answer.Source != "claude" || after.Questions[0].Answer.Outcome != "completed" {
		t.Fatal("confirmation lost", calls, after)
	}
	if len(after.Questions) != 2 || !sameCompletionAnswer(after.Questions[0].Answer, after.Questions[1].Answer) {
		t.Fatal("the requesting PCs received different verdicts")
	}
	retry, err := f.d.askTask(f.entry, "", agentapi.AskTask{Kind: "completion", TaskID: f.task.ID})
	if err != nil || retry.ID != q.ID || !sameCompletionAnswer(retry.Answer, &after.CompletionReview.TaskAnswer) {
		t.Fatal("retry after completion lost its confirmed result", err)
	}
	if f.runChecks(t, r) != 0 {
		t.Fatal("completed task requeued")
	}
	if _, err := os.Stat(filepath.Join(f.dir, "answer-"+q.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("verdict split between synced writes")
	}
}

func TestUnprovenDecisionStaysOpenUntilEvidenceArrives(t *testing.T) {
	f := newCompletionFixture(t, "")
	calls := 0
	r := &folderReceiver{desktop: f.d, agents: []agentworker.Agent{{Name: "codex", Run: func(_ context.Context, _ string, v any) (string, error) {
		calls++
		return `{"outcome":"completed","answer":"The approved guide is present.","source":"file:guide.md","quote":"Release checklist verified."}`, nil
	}}}}
	f.runChecks(t, r)
	f.runChecks(t, r)
	row := f.row(t)
	if row.Status != "working" || row.Revision != f.task.Revision || !row.NeedsConfirmation || row.Questions[0].Answer.Outcome != "unknown" {
		t.Fatal(row)
	}
	inbox, err := f.d.listTaskQuestions(f.entry, "", agentapi.QuestionFilter{Inbox: true})
	if err != nil || len(inbox.Questions) != 1 {
		t.Fatal("originating agent cannot follow up", err)
	}
	// Simulate another poll after a restart.
	f.makeDue(t)
	restarted := &folderReceiver{desktop: &Desktop{root: f.d.root, library: f.d.library, sessions: f.d.sessions}, agents: r.agents}
	f.runChecks(t, restarted)
	if calls != 1 {
		t.Fatal("unchanged evidence called the agent again")
	}
	folder := f.entry.Project.Folders[0]
	const contents = "Release checklist verified."
	putFixture(t, filepath.Join(folder.Path, "guide.md"), contents)
	f.makeDue(t)
	f.runChecks(t, restarted)
	if calls != 1 {
		t.Fatal("reviewed an unobserved local file")
	}
	base := filepath.Join(filepath.Dir(f.dir), "activity-bases")
	if err = os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(base, activityBaselineName(folder.ID, "guide.md")), contents)
	f.makeDue(t)
	f.runChecks(t, restarted)
	if row = f.row(t); calls != 2 || row.Status != "completed" || row.Revision != f.task.Revision+1 {
		t.Fatal("fresh verified evidence did not close the task", calls, row)
	}
}

func TestCompletionReplyFormats(t *testing.T) {
	const object = `{"outcome":"unknown","answer":"No test result is recorded.","source":"","quote":""}`
	for name, tc := range map[string]struct {
		reply    string
		recorded bool
	}{
		"code fence":   {"```json\n" + object + "\n```", true},
		"introduction": {"Here is the result:\n" + object, true},
		"extra field":  {`{"confidence":"low",` + object[1:], true},
		"long answer":  {strings.Replace(object, "No test", strings.Repeat("No test ", 400), 1), true},
		"no object":    {"The assignment is probably unfinished.", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, calls := newCompletionFixture(t, "Exported the guide."), 0
			r := &folderReceiver{desktop: f.d, agents: []agentworker.Agent{{Name: "claude", Run: func(context.Context, string, any) (string, error) {
				calls++
				return tc.reply, nil
			}}}}
			f.runChecks(t, r)
			f.runChecks(t, r)
			f.makeDue(t)
			f.runChecks(t, r)
			if calls != 1 {
				t.Fatal("asked again about unchanged evidence", calls)
			}
			if answer := f.row(t).Questions[0].Answer; (answer != nil && answer.Outcome == "unknown") != tc.recorded {
				t.Fatal(answer)
			}
		})
	}
}

func TestStaleAndOrdinaryAnswersCannotComplete(t *testing.T) {
	f := newCompletionFixture(t, "An earlier result was verified.")
	const msg = "All acceptance checks passed."
	q, err := f.d.askTask(f.entry, "", agentapi.AskTask{Kind: "completion", TaskID: f.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	input := agentapi.AnswerTask{QuestionID: q.ID, TaskRevision: q.TaskRevision, Outcome: "completed", Answer: msg}
	ordinary, err := f.d.askTask(f.entry, "", agentapi.AskTask{Kind: "interactive", TaskID: f.task.ID, Question: "Progress?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.d.answerTask(f.entry, "", agentapi.AnswerTask{QuestionID: ordinary.ID, Answer: msg}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.d.answerTask(f.entry, "", agentapi.AnswerTask{QuestionID: q.ID, Answer: msg}); !errors.Is(err, errCompletionAnswer) {
		t.Fatal(err)
	}
	reply := input
	reply.QuestionID = ordinary.ID
	if _, err = f.d.answerTask(f.entry, "", reply); !errors.Is(err, errCompletionAnswer) {
		t.Fatal(err)
	}
	peer := &Desktop{root: t.TempDir(), library: f.d.library}
	if err = os.CopyFS(peer.projectManifestDir(f.entry), os.DirFS(f.dir)); err != nil {
		t.Fatal(err)
	}
	if _, err = peer.answerTask(f.entry, "", input); !errors.Is(err, errQuestionOwner) {
		t.Fatal("peer closed owner's task", err)
	}
	r := &folderReceiver{desktop: f.d, agents: []agentworker.Agent{{Name: "claude", Run: func(context.Context, string, any) (string, error) {
		taskRequest(t, f.d, "PATCH", "/api/v1/projects/"+f.entry.ID+"/tasks/"+f.task.ID, taskUpdate{Revision: q.TaskRevision, Status: "working", Note: "New work is in progress."}, 200, nil)
		return `{"outcome":"completed","answer":"Checks passed.","source":"report","quote":"earlier result was verified"}`, nil
	}}}}
	f.runChecks(t, r)
	if _, err = f.d.answerTask(f.entry, "", input); !errors.Is(err, errTaskChanged) {
		t.Fatal("accepted stale decision", err)
	}
	if row := f.row(t); row.Status != "working" || row.CompletionReview != nil {
		t.Fatal(row)
	}
	q, err = f.d.askTask(f.entry, "", agentapi.AskTask{Kind: "completion", TaskID: f.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	input.QuestionID, input.TaskRevision = q.ID, q.TaskRevision
	for range 2 {
		if _, err = f.d.answerTask(f.entry, "", input); err != nil {
			t.Fatal(err)
		}
	}
	row := f.row(t)
	if row.Status != "completed" || row.Revision != q.TaskRevision+1 || row.CompletionReview.Source != "interactive" {
		t.Fatal(row)
	}
	previous := completionAnswer(row.AgentTask, f.task.Revision)
	if previous == nil || previous.Outcome != "superseded" {
		t.Fatal("old check claimed completion of a newer revision", previous)
	}
}

func TestAnswerStandsUntilNextTurnEnds(t *testing.T) {
	f := newCompletionFixture(t, "Exported the guide.")
	r := &folderReceiver{desktop: f.d}
	f.runChecks(t, r)
	waiting := func() []agentapi.TaskQuestion {
		t.Helper()
		inbox, err := f.d.listTaskQuestions(f.entry, "", agentapi.QuestionFilter{Inbox: true})
		if err != nil {
			t.Fatal(err)
		}
		return inbox.Questions
	}
	endTurn := func() {
		t.Helper()
		task, err := f.d.scopedTask(f.entry, "", f.task.ID)
		if err != nil {
			t.Fatal(err)
		}
		// The clock may not have advanced since the answer.
		task.CompletionReview.AnsweredAt = task.CompletionReview.AnsweredAt.Add(-time.Second)
		if err = manifest.Write(filepath.Join(f.dir, "task-"+task.ID+".json"), task); err != nil {
			t.Fatal(err)
		}
		if task, _, code := f.d.changeTask(f.entry, nil, task.ID, taskAssignment{}, taskUpdate{Revision: task.Revision}); code != "" || !task.AwaitingReport {
			t.Fatal(code)
		}
	}
	check := waiting()
	if len(check) != 1 {
		t.Fatal(check)
	}
	for _, outcome := range []string{"working", "unknown"} {
		answer := agentapi.AnswerTask{QuestionID: check[0].ID, TaskRevision: check[0].TaskRevision, Outcome: outcome, Answer: "Waiting for approval."}
		if _, err := f.d.answerTask(f.entry, "", answer); err != nil {
			t.Fatal(err)
		}
		if row := f.row(t); len(waiting()) != 0 || row.CompletionReview == nil || row.NeedsConfirmation != (outcome == "unknown") {
			t.Fatal("the owner's answer was not kept", outcome, row)
		}
		endTurn()
		if row := f.row(t); len(waiting()) != 1 || row.CompletionReview != nil || !row.NeedsConfirmation || row.Questions[0].ID != check[0].ID {
			t.Fatal("the answer outlived the turn that it described", outcome, row)
		}
	}
	now := time.Now()
	task := AgentTask{UpdatedAt: now.Add(-48 * time.Hour), taskUpdate: taskUpdate{Revision: 2, Status: "working"}}
	for _, tc := range []struct {
		outcome        string
		age            time.Duration
		stands, needed bool
	}{{"working", 23 * time.Hour, true, false}, {"working", 25 * time.Hour, false, true}, {"unknown", 25 * time.Hour, true, true}} {
		task.CompletionReview = &taskCompletionReview{TaskAnswer: agentapi.TaskAnswer{Outcome: tc.outcome, TaskRevision: 2, AnsweredAt: now.Add(-tc.age)}}
		if row := task.report(now); (completionAnswer(task, 2) != nil) != tc.stands || (row.CompletionReview != nil) != tc.stands || row.NeedsConfirmation != tc.needed {
			t.Fatal(tc, row)
		}
	}
}

func TestFirstHandProgressDuringBackgroundReview(t *testing.T) {
	f := newCompletionFixture(t, "The guide was verified before final approval.")
	target, ok := f.d.completionTarget(f.entry.ID, f.task)
	if !ok {
		t.Fatal("missing workspace")
	}
	base := filepath.Join(filepath.Dir(f.dir), "activity-bases")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(target.folder.Path, "guide.md")
	const draft = "Release guide. Approval is pending."
	putFixture(t, live, draft) // The activity index has not seen it yet.
	q, err := f.d.askTask(f.entry, "", agentapi.AskTask{Kind: "completion", TaskID: f.task.ID})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	r := &folderReceiver{desktop: f.d, agents: []agentworker.Agent{{Name: "claude", Run: func(context.Context, string, any) (string, error) {
		count++
		_, err := f.d.answerTask(f.entry, "", agentapi.AnswerTask{QuestionID: q.ID, TaskRevision: q.TaskRevision, Outcome: "working", Answer: "Final approval is pending."})
		if err != nil {
			t.Fatal(err)
		}
		return `{"outcome":"completed","answer":"Verified.","source":"report","quote":"guide was verified"}`, nil
	}}}}
	f.runChecks(t, r)
	row := f.row(t)
	if count != 1 || row.Status != "working" || row.CompletionReview == nil || row.CompletionReview.Outcome != "working" || row.CompletionReview.Source != "interactive" {
		t.Fatal("overwrote the owner's newer answer", row)
	}
	for _, contents := range []string{draft, "Release guide. Final approval verified."} {
		putFixture(t, live, contents)
		putFixture(t, filepath.Join(base, activityBaselineName(target.folder.ID, "guide.md")), contents)
		p := f.d.completionPacket(target, row.AgentTask)
		proposed, err := json.Marshal(completionDecision{Outcome: "completed", Answer: "Release approved.", Source: "file:guide.md", Quote: contents})
		if err != nil {
			t.Fatal(err)
		}
		result, valid := p.decision(string(proposed))
		if !valid || (result.Outcome == "completed") != (contents != draft) {
			t.Fatal("incorrect evidence freshness after first-hand progress", contents, result)
		}
	}
}

// All processes share the folder lock, so no client may hold it while it sends.
func TestSlowAnswerDoesNotHoldFolderLock(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Slow client")
	body, client := io.Pipe()
	answered := make(chan int)
	go func() {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", body)
		r.SetPathValue("id", entry.ID)
		d.agentAnswerTaskQuestion(w, r)
		answered <- w.Code
	}()
	if _, err := io.WriteString(client, "{"); err != nil { // Returns once the handler reads.
		t.Fatal(err)
	}
	locked := make(chan error)
	go func() {
		release, err := d.registry().LockFolderChanges()
		if err == nil {
			release()
		}
		locked <- err
	}()
	select {
	case err := <-locked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an unfinished request holds the folder lock")
	}
	client.Close()
	if code := <-answered; code != http.StatusBadRequest {
		t.Fatal(code)
	}
}

func TestCompletionCheckTiming(t *testing.T) {
	now := time.Now()
	task := AgentTask{taskUpdate: taskUpdate{Status: "working"}, UpdatedAt: now.Add(-29 * time.Minute)}
	if completionCheckDue(task, now) {
		t.Fatal("recent progress rechecked")
	}
	task.UpdatedAt = now.Add(-31 * time.Minute)
	if !completionCheckDue(task, now) {
		t.Fatal("quiet report ignored")
	}
	task.AwaitingReport, task.TurnEndedAt = true, &now
	if completionCheckDue(task, now) || !completionCheckDue(task, now.Add(2*time.Minute)) {
		t.Fatal("did not give the stopping agent its reporting window")
	}
	task.Status = "completed"
	if completionCheckDue(task, now.Add(time.Hour)) {
		t.Fatal("completed task scheduled")
	}
}

func TestCompletionRefusesChangedFilesAndUnfinishedCheckpoints(t *testing.T) {
	f := newCompletionFixture(t, "")
	folder := f.entry.Project.Folders[0]
	base := filepath.Join(filepath.Dir(f.dir), "activity-bases")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	const contents = "Verified release guide."
	path := filepath.Join(folder.Path, "guide.md")
	putFixture(t, path, contents)
	putFixture(t, filepath.Join(base, activityBaselineName(folder.ID, "guide.md")), contents)
	r := &folderReceiver{desktop: f.d, agents: []agentworker.Agent{{Name: "claude", Run: func(_ context.Context, _ string, v any) (string, error) {
		if !v.(completionPacket).FullScope {
			t.Fatal("missing synced version")
		}
		putFixture(t, path, "Further edits in progress.")
		return `{"outcome":"completed","answer":"Verified guide.","source":"file:guide.md","quote":"Verified release guide."}`, nil
	}}}}
	f.runChecks(t, r)
	f.runChecks(t, r)
	if row := f.row(t); row.Status != "working" || row.CompletionReview != nil {
		t.Fatal("stale file confirmed", row)
	}
	p := completionPacket{Report: contents, Checkpoint: &agentapi.Checkpoint{NextStep: "Run the release tests"}}
	v, ok := p.decision(`{"outcome":"completed","answer":"Verified.","source":"report","quote":"Verified release guide."}`)
	if !ok || v.Outcome != "unknown" {
		t.Fatal("pending checkpoint ignored", v)
	}
}

// The enqueued request and the owner's single atomic result travel over the
// real paired Syncthing processes used by TestProjectAdmissionAndRevocation.
func verifyPeerCompletionCheck(t *testing.T, host, guest *Desktop, hostID, guestPath string, a, b *mcp.ClientSession) {
	t.Helper()
	key := strings.Repeat("9", 32)
	const note = "Verified the release guide against all acceptance checks."
	var created AgentTask
	mcpCall(t, b, "start_task", map[string]any{"task_key": key, "agent": "Editor / Claude", "title": "Validate the guide"}, &created)
	mcpCall(t, b, "update_task", map[string]any{"task_key": key, "note": note}, &created)
	ws, problem := guest.resolveTaskWorkspace(guestPath)
	if problem != nil {
		t.Fatal(problem)
	}
	task, err := guest.scopedTask(ws.entry, ws.folder.ID, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	task.UpdatedAt = time.Now().Add(-time.Hour).UTC()
	task.CreatedAt = task.UpdatedAt
	if err = manifest.Write(filepath.Join(guest.projectManifestDir(ws.entry), "task-"+task.ID+".json"), task); err != nil {
		t.Fatal(err)
	}
	entry, err := host.registry().Read(hostID)
	if err != nil {
		t.Fatal(err)
	}
	awaitPeer(t, "quiet report arriving on the other PC", func() bool {
		arrived, err := host.scopedTask(entry, "", task.ID)
		return err == nil && arrived.UpdatedAt.Equal(task.UpdatedAt)
	})
	watcher := folderReceiver{desktop: host}
	work, err := watcher.completionWork(t.Context(), entry)
	if err != nil || slices.ContainsFunc(work, func(item incomingWork) bool { return strings.HasSuffix(item.id, "/completion/"+task.ID) }) {
		t.Fatal("checked a report that only its own PC can confirm", err)
	}
	mcpCall(t, a, "ask_task", agentapi.AskTask{TaskID: task.ID, Kind: "completion"}, nil)
	var question agentapi.TaskQuestion
	awaitPeer(t, "queued check arriving before the owner's agent starts", func() bool {
		var inbox agentapi.TaskQuestions
		mcpCall(t, b, "list_task_questions", agentapi.QuestionFilter{TaskID: task.ID, Inbox: true}, &inbox)
		if len(inbox.Questions) == 0 {
			return false
		}
		question = inbox.Questions[0]
		return question.Kind == "completion" && question.TaskRevision == task.Revision && question.Answer == nil
	})
	rejectedTool(t, a, "answer_task_question", agentapi.AnswerTask{QuestionID: question.ID, TaskRevision: question.TaskRevision, Outcome: "completed", Answer: "Not the owner."})
	// Restart the invited PC's real sync engine with its original profile.
	// The owner's agent has not answered the pending check yet.
	before, err := guest.Status(ws.entry.ID)
	if err != nil || !before.Sync.Running {
		t.Fatal(err)
	}
	if _, err = guest.saveUpdateProjects("v1.2.3", true); err != nil {
		t.Fatal(err)
	}
	guest.lookup(ws.entry.ID).Stop()
	replacement := &Desktop{root: guest.root, library: guest.library, ignoreTemplate: guest.ignoreTemplate,
		lastProjectPath: guest.lastProjectPath, releaseVersion: "v1.2.3", sessions: guest.snapshot()}
	resumed, err := replacement.RestoreStartupProjects()
	if err != nil || resumed.Entry == nil || resumed.Entry.ID != ws.entry.ID || !resumed.Sync.Running || resumed.Sync.DeviceID != before.Sync.DeviceID {
		t.Fatal("the updated guest did not resume its original identity and project", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	owner := folderReceiver{desktop: replacement, secret: "completion test service", agents: []agentworker.Agent{{Name: "claude", Run: func(_ context.Context, _ string, data any) (string, error) {
		p, ok := data.(completionPacket)
		if !ok || p.Report != note {
			return "NEEDS_AGENT", nil
		}
		return `{"outcome":"completed","answer":"All acceptance checks verified.","source":"report","quote":"against all acceptance checks"}`, nil
	}}}}
	wg.Go(func() { owner.monitor(ctx) })
	awaitPeer(t, "owner-confirmed completion and evidence arriving back on the requesting PC", func() bool {
		var rows struct{ Tasks []AgentTask }
		mcpCall(t, a, "list_tasks", map[string]string{"status": "completed"}, &rows)
		for _, row := range rows.Tasks {
			if row.ID == task.ID && row.Revision == task.Revision+1 && row.CompletionReview != nil && row.CompletionReview.Source == "claude" {
				var answered agentapi.TaskQuestions
				mcpCall(t, a, "list_task_questions", agentapi.QuestionFilter{TaskID: task.ID, AskedHere: true}, &answered)
				return len(answered.Questions) == 1 && answered.Questions[0].Answer != nil && answered.Questions[0].Answer.Outcome == "completed"
			}
		}
		return false
	})
}
