package desktop

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Give a stopping agent time to send its own final report. Older clients
// without hooks are checked after a quiet period, including on app startup.
func completionCheckDue(task AgentTask, now time.Time) bool {
	if task.Status != "working" {
		return false
	}
	if task.AwaitingReport {
		ended := task.UpdatedAt
		if task.TurnEndedAt != nil {
			ended = *task.TurnEndedAt
		}
		return now.Sub(ended) >= 2*time.Minute
	}
	return now.Sub(task.UpdatedAt) >= 30*time.Minute
}

type taskCompletionReview struct {
	agentapi.TaskAnswer
	// A first-hand negative answer covers the file versions available then.
	ObservedFiles map[string]string `json:"observed_file_hashes,omitempty"`
}

// All questions about one revision share its owner's decision. Store it in
// the task itself so a crash cannot separate confirmation from completion.
func completionAnswer(task AgentTask, revision uint64) *agentapi.TaskAnswer {
	if answer := task.CompletionReview; answer != nil && answer.TaskRevision == revision &&
		(answer.Outcome == "completed" || (task.Status == "working" && task.Revision == revision)) {
		return &answer.TaskAnswer
	}
	answer := agentapi.TaskAnswer{AnsweredAt: task.UpdatedAt, TaskRevision: task.Revision, Source: "Syncworking"}
	switch {
	case task.Status == "completed" && (revision == task.Revision-1 || revision == task.Revision):
		answer.Outcome, answer.Text = "completed", task.Note
	case task.Revision > revision:
		answer.Outcome, answer.Text = "superseded", "A newer task report superseded this check."
	default:
		return nil
	}
	return &answer
}

func sameCompletionAnswer(a, b *agentapi.TaskAnswer) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// The caller holds agentMu and has verified the local writer. A normal Q&A
// reply never reaches this path. Peers only receive the resulting task.
func (d *Desktop) recordCompletionReview(entry projects.Entry, q storedQuestion, task AgentTask, in agentapi.AnswerTask, source string) (agentapi.TaskQuestion, error) {
	dir := d.projectManifestDir(entry)
	view, err := questionWithAnswer(dir, q, task)
	if err != nil {
		return view, err
	}
	if in.TaskRevision != q.TaskRevision || (in.Outcome != "completed" && in.Outcome != "working" && in.Outcome != "unknown") {
		return view, errCompletionAnswer
	}
	if source == "" {
		source = "interactive"
	}
	answer := task.CompletionReview
	if answer != nil && answer.TaskRevision == in.TaskRevision && answer.Outcome == in.Outcome && answer.Text == in.Answer && answer.Source == source &&
		(task.Revision == in.TaskRevision || (task.Status == "completed" && answer.Outcome == "completed")) {
		return view, nil
	}
	if task.Status != "working" || task.Revision != in.TaskRevision {
		return view, errTaskChanged
	}
	if in.Outcome == "completed" {
		if _, err = task.applyUpdate(taskUpdate{Revision: in.TaskRevision, Status: "completed", Note: in.Answer}); err != nil {
			return view, err
		}
	}
	review := &taskCompletionReview{TaskAnswer: agentapi.TaskAnswer{Text: in.Answer, AnsweredAt: time.Now().UTC(), TaskRevision: in.TaskRevision, Outcome: in.Outcome, Source: source}}
	if source == "interactive" && in.Outcome != "completed" {
		if target, ok := d.completionTarget(entry.ID, task); ok {
			review.ObservedFiles = d.completionPacket(target, task).fileHashes()
		}
	}
	task.CompletionReview = review
	if err = manifest.Write(filepath.Join(dir, "task-"+task.ID+".json"), task); err != nil {
		return view, err
	}
	view.Answer = &review.TaskAnswer
	return view, nil
}

type completionTarget struct {
	entry  projects.Entry
	folder projects.Folder // Empty for a legacy report with no unique folder.
}

func (d *Desktop) completionTarget(entryID string, task AgentTask) (completionTarget, bool) {
	entry, err := d.registry().Read(entryID)
	if err != nil || entry.Project.ID != task.ProjectID {
		return completionTarget{}, false
	}
	target := completionTarget{entry: entry}
	id := task.FolderID
	if id == "" {
		if len(entry.Project.Folders) != 1 {
			return target, true
		}
		id = entry.Project.Folders[0].ID
	}
	folder, ok := entry.Project.FolderByID(id)
	if !ok {
		return target, false
	}
	ws, problem := d.resolveTaskWorkspace(folder.Path)
	if problem != nil || ws.entry.ID != entryID || ws.folder.ID != id || ws.relative != "." {
		return target, task.FolderID == ""
	}
	target.folder = ws.folder
	return target, true
}

func (r *folderReceiver) completionWork(ctx context.Context, entry projects.Entry) ([]incomingWork, error) {
	d := r.desktop
	tasks, err := d.readProjectTasks(entry, "working", "")
	if err != nil || len(tasks) == 0 {
		return nil, err
	}
	dir := d.projectManifestDir(entry)
	questions, err := readTaskQuestions(dir, tasks, "")
	if err != nil {
		return nil, err
	}
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var work []incomingWork
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var check agentapi.TaskQuestion
		for _, q := range questions[task.ID] {
			if q.Kind == "completion" && q.TaskRevision == task.Revision {
				check = q
				break
			}
		}
		id := entry.ID + "/completion/" + task.ID
		if check.ID == "" {
			if completionCheckDue(task, now) {
				work = append(work, incomingWork{id: id, run: func(context.Context) error {
					target, ok := d.completionTarget(entry.ID, task)
					if !ok {
						return nil
					}
					_, err := d.askAtRevision(target.entry, task.FolderID, agentapi.AskTask{TaskID: task.ID, Kind: "completion"}, task.Revision)
					if errors.Is(err, errTaskChanged) {
						return nil
					}
					return err
				}})
			}
			continue
		}
		if task.Writer != writer || len(r.agents) == 0 {
			continue
		}
		if check.Answer != nil && now.Sub(check.Answer.AnsweredAt) < completionProbeInterval {
			continue
		}
		work = append(work, incomingWork{id: id, lane: modelLane, run: func(ctx context.Context) error {
			return r.reviewCompletion(ctx, entry.ID, task, check)
		}})
	}
	return work, nil
}
