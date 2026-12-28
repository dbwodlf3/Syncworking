package desktop

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Only the PC that registered a task writes its record. When that PC is gone,
// the project manager puts the task away with a separate record. It covers one
// revision, so a later report opens the task again.
type taskClosure struct {
	agentapi.TaskAnswer
	TaskID string `json:"task_id"`
	Writer string `json:"writer_id"`
}

func readTaskClosure(dir, id string) (taskClosure, bool, error) {
	c, found, err := manifest.ReadIntact[taskClosure](filepath.Join(dir, "closure-"+id+".json"))
	return c, found && c.TaskID == id && c.Outcome == "closed" && !c.AnsweredAt.IsZero(), err
}

func (w workListing) taskClosures() (map[string]taskClosure, error) {
	records, err := w.desktop.taskClosureRecords.From(w.files, "closure-", func(id string) (taskClosure, bool, error) {
		return readTaskClosure(w.dir, id)
	})
	closures := make(map[string]taskClosure, len(records))
	for _, c := range records {
		closures[c.TaskID] = c
	}
	return closures, err
}

// apply leaves a task open that its own PC has confirmed since.
func (c taskClosure) apply(task AgentTask, now time.Time) AgentTask {
	if task.Revision == c.TaskRevision && task.report(now).NeedsConfirmation {
		task.Status, task.UpdatedAt = "completed", c.AnsweredAt
		task.CompletionReview = &taskCompletionReview{TaskAnswer: c.TaskAnswer}
	}
	return task
}

// canClose reports whether this PC's project manager may put a task away.
func canClose(entry projects.Entry, writer string, task TaskReport) bool {
	return entry.CanManage() && task.Writer != writer && task.NeedsConfirmation
}

// CloseProjectTask lets the project manager put away an unconfirmed task of
// another PC, for example one that left the project.
func (d *Desktop) CloseProjectTask(projectID, taskID string, revision uint64) error {
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return err
	}
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	dir := d.projectManifestDir(entry)
	task, err := d.scopedTask(entry, "", taskID)
	if errors.Is(err, errQuestionMissing) || errors.Is(err, errQuestionArguments) {
		return errTaskMissing
	}
	if err != nil {
		return err
	}
	writer, err := manifest.WriterID(dir)
	if err != nil {
		return err
	}
	if task.Revision != revision || !canClose(entry, writer, task.report(time.Now())) {
		return errTaskChanged
	}
	return manifest.Write(filepath.Join(dir, "closure-"+task.ID+".json"), taskClosure{TaskID: task.ID, Writer: writer, TaskAnswer: agentapi.TaskAnswer{
		Outcome: "closed", TaskRevision: revision, AnsweredAt: time.Now().UTC(), Source: d.activityDeviceName(),
		Code: "completion_closed", Text: "The project manager closed this report. Its PC did not confirm a result.",
	}})
}
