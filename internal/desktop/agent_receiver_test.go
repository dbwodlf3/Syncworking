package desktop

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestScopeAndCheckpointThroughMCP(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Scope")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	key := strings.Repeat("a", 32)
	start := map[string]any{"task_key": key, "agent": "Editor", "title": "Edit docs", "paths": []string{"docs"}}
	var task TaskReport
	mcpCall(t, client, "start_task", start, &task)
	var overlap agentapi.ScopeResult
	mcpCall(t, client, "check_work_scope", agentapi.CheckScope{Paths: []string{"docset"}}, &overlap)
	if len(overlap.Overlaps) != 0 {
		t.Fatal("sibling prefix falsely claimed")
	}
	mcpCall(t, client, "check_work_scope", agentapi.CheckScope{Paths: []string{"DOCS/guide.md"}}, &overlap)
	if len(overlap.Overlaps) != 1 || overlap.Overlaps[0].ID != task.ID {
		t.Fatal(overlap)
	}
	other := map[string]any{"task_key": strings.Repeat("b", 32), "agent": "Peer", "title": "Edit guide", "paths": []string{"docs/guide.md"}}
	var peer TaskReport
	mcpCall(t, client, "start_task", other, &peer)
	if len(peer.Overlaps) != 1 || peer.Overlaps[0].ID != task.ID {
		t.Fatal("start omitted existing claim", peer)
	}
	update := map[string]any{"task_key": key, "note": "First pass finished", "checkpoint": agentapi.Checkpoint{ChangedPaths: []string{"docs/notes.md"}, NextStep: "Review the guide"}}
	mcpCall(t, client, "update_task", update, &task)
	update["revision"] = 1 // The first response was lost.
	mcpCall(t, client, "update_task", update, &task)
	if task.Revision != 2 || task.Checkpoint == nil || task.Checkpoint.NextStep != "Review the guide" {
		t.Fatal(task)
	}
	for _, c := range []agentapi.Checkpoint{{ChangedPaths: []string{"../outside"}}, {ChangedPaths: slices.Repeat([]string{"docs/a.md"}, 33)}, {NextStep: strings.Repeat("a", 1025)}} {
		update["checkpoint"] = c
		if message := rejectedTool(t, client, "update_task", update); !strings.Contains(message, "32 changed_paths") {
			t.Fatal("a checkpoint limit was not named", message)
		}
	}
	restarted := &Desktop{root: d.root, library: d.library}
	rows, err := restarted.ProjectTasks(entry.ID)
	if err != nil || !slices.ContainsFunc(rows, func(row ProjectTask) bool {
		return row.ID == task.ID && row.Checkpoint != nil && slices.Equal(row.Checkpoint.ChangedPaths, []string{"docs/notes.md"})
	}) {
		t.Fatal(rows, err)
	}
}

func TestOpenReportCanChangeItsPaths(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Paths")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	key := strings.Repeat("a", 32)
	start := map[string]any{"task_key": key, "agent": "Editor", "title": "Edit docs", "paths": []string{"docs"}}
	var task TaskReport
	mcpCall(t, client, "start_task", start, &task)
	mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "The parser needs a fix",
		"checkpoint": agentapi.Checkpoint{ChangedPaths: []string{"src/parser.go"}}}, nil)
	var peer TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": strings.Repeat("b", 32), "agent": "Peer", "title": "Rewrite parser", "paths": []string{"src/parser.go"}}, &peer)
	if len(peer.Overlaps) != 1 || !slices.Equal(peer.Overlaps[0].Paths, []string{"src/parser.go"}) {
		t.Fatal("a file reported as changed was not claimed", peer.Overlaps)
	}
	start["title"], start["paths"] = "Edit docs and parser", []string{"docs", "src"}
	for range 2 {
		var widened TaskReport
		mcpCall(t, client, "start_task", start, &widened)
		if widened.ID != task.ID || widened.Revision != 3 || widened.Scope != "docs\nsrc" || widened.Note != "The parser needs a fix" || len(widened.Overlaps) != 1 {
			t.Fatal("the open report did not take the new paths once", widened)
		}
	}
	mcpCall(t, client, "complete_task", map[string]any{"task_key": key, "note": "Fixed and tested"}, nil)
	start["title"] = "Another assignment"
	rejectedTool(t, client, "start_task", start)
}

func TestQuestionWithInsufficientEvidenceWaitsForCheckpoint(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Inbox")
	folder := entry.Project.Folders[0]
	client := mcpSession(t, d, folder.Path)
	key := strings.Repeat("a", 32)
	var task TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": key, "agent": "Claude", "title": "Draft"}, &task)
	var q agentapi.TaskQuestion
	mcpCall(t, client, "ask_task", agentapi.AskTask{TaskID: task.ID, Question: "Which check passed?"}, &q)
	ws, problem := d.resolveTaskWorkspace(folder.Path)
	if problem != nil {
		t.Fatal(problem)
	}
	calls := 0
	r := folderReceiver{desktop: d, secret: "local", agents: []agentworker.Agent{{Name: "claude", Run: func(_ context.Context, _ string, data any) (string, error) {
		calls++
		if data.(map[string]any)["latest_report"] == "" {
			return "NEEDS_AGENT", nil
		}
		return "The preview passed.", nil
	}}}}
	for range 2 {
		if err := r.answer(t.Context(), ws, q); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("same evidence sent repeatedly", calls)
	}
	mcpCall(t, client, "update_task", map[string]any{"task_key": key, "note": "The preview passed."}, nil)
	if err := r.answer(t.Context(), ws, q); err != nil {
		t.Fatal(err)
	}
	inbox, err := d.listTaskQuestions(entry, folder.ID, agentapi.QuestionFilter{TaskID: task.ID})
	if err != nil || len(inbox.Questions) != 1 || inbox.Questions[0].Answer == nil || inbox.Questions[0].Answer.Source != "claude" || inbox.Questions[0].Answer.TaskRevision != 2 {
		t.Fatal(inbox, err)
	}
	if err := r.answer(t.Context(), ws, q); err != nil || calls != 2 {
		t.Fatal("answered question was dispatched again", calls, err)
	}
}

// An agent can sign out while work that was given to it waits or runs.
func TestWorkKeepsTheAgentsOfItsPass(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Inbox")
	client := mcpSession(t, d, entry.Project.Folders[0].Path)
	var task TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Claude", "title": "Draft"}, &task)
	mcpCall(t, client, "ask_task", agentapi.AskTask{TaskID: task.ID, Question: "Which check passed?"}, nil)
	calls := 0
	signedIn := []agentworker.Agent{{Name: "claude", Run: func(context.Context, string, any) (string, error) {
		calls++
		return "The preview passed.", nil
	}}}
	r := folderReceiver{desktop: d, secret: "local", currentAgents: func() []agentworker.Agent { return signedIn }}
	work, err := r.collect(t.Context())
	if err != nil || len(work) != 1 || work[0].lane != modelLane {
		t.Fatal(work, err)
	}
	signedIn = nil
	if later, err := r.collect(t.Context()); err != nil || len(later) != 0 {
		t.Fatal("asks an agent that signed out", later, err)
	}
	if err := work[0].run(t.Context()); err != nil || calls != 1 {
		t.Fatal("a later pass changed the work of an earlier one", calls, err)
	}
}

func TestIdleAgentWakesForQuestionAndAnswer(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Wait")
	dir := entry.Project.Folders[0].Path
	client, waiting := mcpSession(t, d, dir), mcpSession(t, d, dir)
	var task TaskReport
	mcpCall(t, client, "start_task", map[string]any{"task_key": strings.Repeat("c", 32), "agent": "Editor", "title": "Check"}, &task)
	type inbox struct {
		Cursor  string
		Changed bool
		Notices []struct{ Kind, ID string }
	}
	var first inbox
	mcpCall(t, waiting, "wait_for_work", map[string]any{"timeout_seconds": 0}, &first)
	if first.Changed || first.Cursor == "" {
		t.Fatal(first)
	}
	type asked struct {
		question agentapi.TaskQuestion
		err      error
	}
	result := make(chan asked, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		q, err := d.askTask(entry, entry.Project.Folders[0].ID, agentapi.AskTask{TaskID: task.ID, Question: "Progress?", Kind: "interactive"})
		result <- asked{q, err}
	}()
	var view inbox
	mcpCall(t, waiting, "wait_for_work", map[string]any{"timeout_seconds": 6, "cursor": first.Cursor}, &view)
	request := <-result
	if request.err != nil || !view.Changed || len(view.Notices) != 1 || view.Notices[0].Kind != "question" || view.Notices[0].ID != request.question.ID {
		t.Fatal(view, request.err)
	}
	first = view
	mcpCall(t, client, "answer_task_question", agentapi.AnswerTask{QuestionID: request.question.ID, Answer: "Ready"}, nil)
	var answered inbox
	mcpCall(t, waiting, "wait_for_work", map[string]any{"timeout_seconds": 0, "cursor": first.Cursor}, &answered)
	if !answered.Changed || len(answered.Notices) != 1 || answered.Notices[0].Kind != "answer" {
		t.Fatal(answered)
	}
	mcpCall(t, waiting, "wait_for_work", map[string]any{"timeout_seconds": 0, "cursor": answered.Cursor}, &first)
	if first.Changed || len(first.Notices) != 0 {
		t.Fatal("unchanged inbox woke again", first)
	}
}

// Both monitors read only their own installation's records and files. The
// requests, file bytes, completion evidence and receipts cross real Syncthing.
func verifyResidentPeers(t *testing.T, host, guest *Desktop, a, b *mcp.ClientSession, jobID, taskID string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var monitors sync.WaitGroup
	defer func() { cancel(); monitors.Wait() }()
	reviewer := agentworker.Agent{Name: "claude", Run: func(_ context.Context, _ string, data any) (string, error) {
		p := data.(handoff.ReviewPacket)
		if len(p.Files["scene.txt"]) == 0 {
			return "", context.Canceled
		}
		return "Reviewed the synchronized scene text.", nil
	}}
	first := folderReceiver{desktop: host, secret: "first installation"}
	second := folderReceiver{desktop: guest, secret: "second installation", agents: []agentworker.Agent{reviewer}}
	monitors.Go(func() { first.monitor(ctx) })
	monitors.Go(func() { second.monitor(ctx) })
	awaitPeer(t, "automatic local agent offer", func() bool {
		var offers handoff.Workers
		mcpCall(t, a, "list_workers", handoff.Empty{}, &offers)
		verifiers := 0
		for _, w := range offers.Workers {
			if w.Service == handoff.Verify && w.Available {
				verifiers++
			}
		}
		return verifiers == 2 && slices.ContainsFunc(offers.Workers, func(w handoff.WorkerStatus) bool { return w.Service == handoff.Review && w.Available })
	})
	in := handoff.Request{RequestKey: strings.Repeat("e", 32), Agent: "Codex", Title: "Check the scene", Instructions: "Review the supplied scene text", Requirements: "Text", InputPaths: []string{"scene.txt"}, Service: handoff.Review, RequiredTags: []string{"claude"}}
	var review handoff.Job
	mcpCall(t, a, "request_handoff", in, &review)
	in.Service, in.RequestKey, in.RequiredTags = handoff.Verify, strings.Repeat("f", 32), []string{"sha256"}
	var check handoff.Job
	mcpCall(t, a, "request_handoff", in, &check)
	mcpCall(t, b, "ask_task", agentapi.AskTask{TaskID: taskID, Question: "Latest status?", Kind: "status"}, nil)
	awaitPeer(t, "review evidence and independent output receipt", func() bool {
		var d, previous, verified handoff.Detail
		if mcpTry(t, a, "get_handoff", handoff.Lookup{ID: review.ID}, &d) != "" || mcpTry(t, a, "get_handoff", handoff.Lookup{ID: check.ID}, &verified) != "" ||
			mcpTry(t, b, "get_handoff", handoff.Lookup{ID: jobID}, &previous) != "" {
			return false
		}
		return d.Report.Evidence != nil && d.Report.Status == "completed" && d.Report.Note == "Reviewed the synchronized scene text." &&
			slices.Equal(d.Report.Evidence.Inputs, review.Inputs) && verified.Report.Evidence != nil && slices.Equal(verified.Report.Evidence.Inputs, check.Inputs) &&
			previous.Delivery != nil && slices.Equal(previous.Delivery.Outputs, previous.Report.Outputs)
	})
	awaitPeer(t, "automatic task answer from the original PC", func() bool {
		var qs agentapi.TaskQuestions
		mcpCall(t, b, "list_task_questions", agentapi.QuestionFilter{TaskID: taskID}, &qs)
		return slices.ContainsFunc(qs.Questions, func(q agentapi.TaskQuestion) bool {
			return q.Kind == "status" && q.Answer != nil && q.Answer.Source == "Syncworking" && strings.Contains(q.Answer.Text, "completed")
		})
	})
}
