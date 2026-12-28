package desktop

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// ProjectWork holds the rows of the window's task list, which is all open work
// of a project, what ended during the last day and the newest entries before.
type ProjectWork struct {
	Tasks    []ProjectTask     `json:"tasks"`
	Handoffs []handoff.Summary `json:"handoffs"`
	Finished int               `json:"finished"` // Includes the entries left out.
}

type ProjectTask struct {
	TaskReport
	CanComplete bool                    `json:"can_complete,omitempty"`
	CanClose    bool                    `json:"can_close,omitempty"`
	Questions   []agentapi.TaskQuestion `json:"questions,omitempty"`
}

// ProjectWork reads synced metadata without opening or hashing any artifacts.
func (d *Desktop) ProjectWork(id string, finished int) (ProjectWork, error) {
	var work ProjectWork
	entry, err := d.registry().Read(id)
	if err != nil {
		return work, err
	}
	listing, err := d.listWork(entry)
	if err != nil {
		return work, err
	}
	tasks, err := listing.tasks("", "")
	if err != nil {
		return work, err
	}
	if work.Handoffs, err = listing.projectHandoffs(); err != nil {
		return work, err
	}
	var ends []time.Time
	for _, task := range tasks {
		if task.finished() {
			ends = append(ends, task.UpdatedAt)
		}
	}
	for _, job := range work.Handoffs {
		if finishedHandoff(job) {
			ends = append(ends, job.UpdatedAt)
		}
	}
	work.Finished = len(ends)
	if finished = max(finished, 0); finished < len(ends) {
		slices.SortFunc(ends, func(a, b time.Time) int { return b.Compare(a) })
		// Keep the last day and the requested number of newest entries.
		// Several records can share the cutoff time. Consume only the slots
		// left for them, in the stable order of the two lists.
		cutoff, yesterday := ends[finished], time.Now().Add(-24*time.Hour)
		ties := 0
		for i := finished - 1; i >= 0 && ends[i].Equal(cutoff); i-- {
			ties++
		}
		omit := func(at time.Time) bool {
			if at.Equal(cutoff) && ties > 0 {
				ties--
				return false
			}
			return !at.After(cutoff) && !at.After(yesterday)
		}
		tasks = slices.DeleteFunc(tasks, func(t AgentTask) bool { return t.finished() && omit(t.UpdatedAt) })
		work.Handoffs = slices.DeleteFunc(work.Handoffs, func(j handoff.Summary) bool { return finishedHandoff(j) && omit(j.UpdatedAt) })
	}
	// Only construct reports and join questions for the rows the window requested.
	work.Tasks, err = listing.projectTasks(tasks)
	return work, err
}

func (w workListing) projectTasks(tasks []AgentTask) ([]ProjectTask, error) {
	writer, err := manifest.LocalWriterID(w.dir)
	if err != nil {
		return nil, err
	}
	asked, err := w.taskQuestions(tasks)
	if err != nil {
		return nil, err
	}
	questions := make(map[string][]agentapi.TaskQuestion)
	for _, q := range asked {
		// A newer report has settled this check. A placeholder needs none.
		if q.Kind == "completion" && (q.task.placeholder() || (q.Answer != nil && q.Answer.Outcome == "superseded")) {
			continue
		}
		questions[q.TaskID] = append(questions[q.TaskID], q.TaskQuestion)
	}
	rows := make([]ProjectTask, 0, len(tasks))
	now, claims := time.Now(), openClaims(tasks)
	for _, task := range tasks {
		report := task.report(now)
		report.Overlaps = overlapsWith(task, claims)
		rows = append(rows, ProjectTask{TaskReport: report, Questions: questions[task.ID],
			CanComplete: task.Status == "working" && task.Writer == writer, CanClose: canClose(w.entry, writer, report)})
	}
	return rows, nil
}

// taskClaim is an open task with the files that it reports to edit.
type taskClaim struct {
	AgentTask
	files []string
}

// claimedFiles leaves out a claim on a whole folder, which would match every task
// in it and warn of nothing.
func claimedFiles(task AgentTask) []string {
	if task.finished() || !task.PrivateEdit {
		return nil
	}
	return slices.DeleteFunc(task.claims(), func(path string) bool { return path == "." })
}

// openClaims are few, however many finished tasks a project keeps.
func openClaims(tasks []AgentTask) []taskClaim {
	var claims []taskClaim
	for _, task := range tasks {
		if files := claimedFiles(task); len(files) > 0 {
			claims = append(claims, taskClaim{task, files})
		}
	}
	return claims
}

// overlapsWith lists the open tasks on other PCs that report the same files.
func overlapsWith(task AgentTask, claims []taskClaim) []agentapi.ScopeMatch {
	files := claimedFiles(task)
	if len(files) == 0 {
		return nil
	}
	var matches []agentapi.ScopeMatch
	for _, other := range claims {
		if other.Writer == task.Writer || other.FolderID != task.FolderID {
			continue
		}
		if paths := intersectPaths(files, other.files); len(paths) > 0 {
			matches = append(matches, agentapi.ScopeMatch{ID: other.ID, Kind: "task", Title: other.Title, Device: other.Device, Paths: paths, InUnsharedWorktree: other.InUnsharedWorktree})
		}
	}
	return matches
}

func (d *Desktop) projectHandoffs(entry projects.Entry) ([]handoff.Summary, error) {
	w, err := d.listWork(entry)
	if err != nil {
		return nil, err
	}
	return w.projectHandoffs()
}

func (w workListing) projectHandoffs() ([]handoff.Summary, error) {
	rows := []handoff.Summary{}
	for _, folder := range w.entry.Project.Folders {
		catalog := handoff.OpenCatalog(w.dir, folder.ID)
		catalog.Entries = w.files
		list, err := catalog.List(context.Background(), handoff.Filter{})
		if err != nil {
			return nil, err
		}
		for _, job := range list.Handoffs {
			job.FolderID = folder.ID
			if filepath.IsAbs(folder.Path) { // Otherwise this PC has no copy of the folder.
				job.CanCancel = catalog.CanCancel(job)
				if job.CanCancel && strings.HasPrefix(job.Service, "app.") && catalog.CanStopApp(job.ID) {
					job.StopFolder = folder.ID
				}
				catalog.CheckInputs(folder.Path, &job)
			}
			rows = append(rows, job)
		}
	}
	slices.SortStableFunc(rows, func(a, b handoff.Summary) int {
		return cmp.Or(openFirst(finishedHandoff(a), finishedHandoff(b)), b.UpdatedAt.Compare(a.UpdatedAt))
	})
	return rows, nil
}

func (task AgentTask) finished() bool { return task.Status != "working" }

func finishedHandoff(job handoff.Summary) bool {
	return job.Status == "completed" || job.Status == "declined"
}

// openFirst orders finished entries behind open ones.
func openFirst(aFinished, bFinished bool) int {
	switch {
	case aFinished == bFinished:
		return 0
	case aFinished:
		return 1
	default:
		return -1
	}
}
