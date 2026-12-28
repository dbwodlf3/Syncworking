package desktop

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	// A first-hand negative answer covers these file versions. An empty hash
	// stands for a missing file. Files that could not be read are left out.
	ObservedFiles map[string]string `json:"observed_file_hashes,omitempty"`
}

const unverifiedCompletion = "The available evidence does not verify completion of the whole assignment."

// All questions about one revision share its owner's decision. Store it in
// the task itself so a crash cannot separate confirmation from completion.
func completionAnswer(task AgentTask, revision uint64) *agentapi.TaskAnswer {
	review := task.CompletionReview
	if review != nil && review.TaskRevision == revision && (task.Status == "completed" || task.standingReview(time.Now()) != nil) {
		return &review.TaskAnswer
	}
	answer := agentapi.TaskAnswer{AnsweredAt: task.UpdatedAt, TaskRevision: task.Revision, Source: "Syncworking"}
	switch {
	case task.Status == "completed" && review == nil && (revision == task.Revision-1 || revision == task.Revision):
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
func (d *Desktop) recordCompletionReview(entry projects.Entry, q storedQuestion, task AgentTask, in agentapi.AnswerTask, origin answerOrigin) (agentapi.TaskQuestion, error) {
	dir := d.projectManifestDir(entry)
	view, err := questionWithAnswer(dir, q, task)
	if err != nil {
		return view, err
	}
	if in.TaskRevision != q.TaskRevision || (in.Outcome != "completed" && in.Outcome != "working" && in.Outcome != "unknown") {
		return view, errCompletionAnswer
	}
	source := cmp.Or(origin.name, "interactive")
	if answer := view.Answer; answer != nil && answer.TaskRevision == in.TaskRevision && answer.Outcome == in.Outcome && answer.Text == in.Answer && answer.Source == source {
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
	review := &taskCompletionReview{ObservedFiles: origin.observed, TaskAnswer: agentapi.TaskAnswer{Text: in.Answer, AnsweredAt: time.Now().UTC(), TaskRevision: in.TaskRevision, Outcome: in.Outcome, Source: source}}
	if in.Answer == unverifiedCompletion {
		review.Code = "completion_unverified"
	}
	task.CompletionReview = review
	if err = manifest.Write(filepath.Join(dir, "task-"+task.ID+".json"), task); err != nil {
		return view, err
	}
	view.Answer = &review.TaskAnswer
	return view, nil
}

func (d *Desktop) dropPlaceholder(entry projects.Entry, task AgentTask) error {
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	current, err := d.scopedTask(entry, task.FolderID, task.ID)
	if err != nil || !current.placeholderExpired(time.Now()) {
		return err
	}
	return os.Remove(filepath.Join(d.projectManifestDir(entry), "task-"+task.ID+".json"))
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

// Read the local tasks and their questions once per project. Completion
// checks are project-wide. Other questions go only to the matching folder.
func (r *folderReceiver) taskWork(ctx context.Context, listing workListing) ([]incomingWork, map[string][]agentapi.TaskQuestion, error) {
	d, entry := r.desktop, listing.entry
	writer, err := manifest.LocalWriterID(listing.dir)
	if err != nil || writer == "" {
		return nil, nil, err
	}
	tasks, err := listing.tasks("", "")
	if err != nil {
		return nil, nil, err
	}
	tasks = slices.DeleteFunc(tasks, func(t AgentTask) bool { return t.Writer != writer })
	questions, err := listing.taskQuestions(tasks)
	if err != nil {
		return nil, nil, err
	}
	inbox := make(map[string][]agentapi.TaskQuestion)
	checks := make(map[string]agentapi.TaskQuestion)
	for _, q := range slices.Backward(questions) { // The oldest check of a revision wins.
		if q.Kind == "completion" {
			if q.TaskRevision == q.task.Revision {
				checks[q.TaskID] = q.TaskQuestion
			}
		} else if needsOwnerAnswer(q.TaskQuestion, q.task) {
			inbox[q.task.FolderID] = append(inbox[q.task.FolderID], q.TaskQuestion)
		}
	}
	now := time.Now()
	var work []incomingWork
	for _, task := range tasks {
		if task.finished() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		id := entry.ID + "/completion/" + task.ID
		if task.placeholder() {
			if task.placeholderExpired(now) {
				work = append(work, incomingWork{id: id, run: func(context.Context) error { return d.dropPlaceholder(entry, task) }})
			}
			continue
		}
		check, asked := checks[task.ID]
		if !asked {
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
		if len(r.agents) == 0 || (task.AwaitingReport && !completionCheckDue(task, now)) ||
			(check.Answer != nil && now.Sub(check.Answer.AnsweredAt) < completionProbeInterval) {
			continue
		}
		work = append(work, incomingWork{id: id, lane: modelLane, run: func(ctx context.Context) error {
			return r.reviewCompletion(ctx, entry.ID, task, check)
		}})
	}
	return work, inbox, nil
}
