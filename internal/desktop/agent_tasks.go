package desktop

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type taskStart struct {
	Agent string `json:"agent"`
	Title string `json:"title"`
	Scope string `json:"scope"`
}

type taskUpdate struct {
	Revision   uint64               `json:"revision"`
	Status     string               `json:"status"`
	Note       string               `json:"note"`
	Checkpoint *agentapi.Checkpoint `json:"checkpoint,omitempty"`
}

type AgentTask struct {
	taskStart
	taskUpdate
	ID               string                `json:"id"`
	ProjectID        string                `json:"shared_project_id"`
	FolderID         string                `json:"folder_id,omitempty"`
	PrivateEdit      bool                  `json:"private_edit,omitempty"`
	Provisional      bool                  `json:"provisional,omitempty"`
	AwaitingReport   bool                  `json:"awaiting_report,omitempty"`
	TurnEndedAt      *time.Time            `json:"turn_ended_at,omitempty"`
	CompletionReview *taskCompletionReview `json:"completion_review,omitempty"`
	Writer           string                `json:"writer_id"`
	Device           string                `json:"device"`
	CreatedAt        time.Time             `json:"created_at"`
	UpdatedAt        time.Time             `json:"updated_at"`
}

type TaskReport struct {
	AgentTask
	NeedsConfirmation bool                     `json:"needs_confirmation,omitempty"`
	Overlaps          []agentapi.ScopeMatch    `json:"overlaps,omitempty"`
	FileConflicts     *agentapi.ScopeConflicts `json:"file_conflicts,omitempty"`
}

func (task AgentTask) report(now time.Time) TaskReport {
	needs := task.AwaitingReport || now.Sub(task.UpdatedAt) >= 24*time.Hour
	if review := task.CompletionReview; review != nil && review.TaskRevision == task.Revision {
		needs = review.Outcome == "unknown" || now.Sub(review.AnsweredAt) >= 24*time.Hour
	}
	return TaskReport{AgentTask: task, NeedsConfirmation: task.Status == "working" && needs}
}

func (s taskStart) valid() bool {
	return projects.ValidLabel(s.Agent) && projects.ValidLabel(s.Title) &&
		strings.TrimSpace(s.Scope) != "" && len(s.Scope) <= 1024
}

type taskAssignment struct {
	taskStart
	FolderID    string `json:"folder_id,omitempty"`
	Provisional bool   `json:"provisional,omitempty"`
}

// Folder-scoped clients supply paths relative to their workspace. Project-wide
// clients supply the recorded scope and can omit the folder for older tasks.
func readTaskAssignment(w http.ResponseWriter, r *http.Request, entry projects.Entry, workspace *taskWorkspace) (taskAssignment, bool) {
	var assignment taskAssignment
	if workspace == nil {
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &assignment) {
			writeAgentError(w, http.StatusBadRequest, "invalid_task")
			return taskAssignment{}, false
		}
		if assignment.FolderID != "" {
			if _, exists := entry.Project.FolderByID(assignment.FolderID); !exists {
				writeAgentError(w, http.StatusBadRequest, "invalid_folder")
				return taskAssignment{}, false
			}
		} else if len(entry.Project.Folders) == 1 {
			assignment.FolderID = entry.Project.Folders[0].ID
		}
	} else {
		var input struct {
			Agent       string   `json:"agent"`
			Title       string   `json:"title"`
			Paths       []string `json:"paths"`
			Provisional bool     `json:"provisional,omitempty"`
		}
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &input) {
			writeAgentError(w, http.StatusBadRequest, "invalid_task")
			return taskAssignment{}, false
		}
		scope, ok := workspace.taskScope(input.Paths)
		if !ok {
			writeAgentError(w, http.StatusBadRequest, "invalid_workspace_paths")
			return taskAssignment{}, false
		}
		assignment.taskStart = taskStart{Agent: input.Agent, Title: input.Title, Scope: scope}
		assignment.FolderID = workspace.folder.ID
		assignment.Provisional = input.Provisional
	}
	if !assignment.valid() || (assignment.Provisional && workspace == nil) {
		writeAgentError(w, http.StatusBadRequest, "invalid_task")
		return taskAssignment{}, false
	}
	return assignment, true
}

func taskStatusValid(status string) bool {
	return status == "working" || status == "completed"
}

var errTaskChanged = errors.New("작업 보고가 변경되었습니다. 최신 상태를 확인하세요")

func (t *AgentTask) applyUpdate(update taskUpdate) (bool, error) {
	if update.Checkpoint == nil {
		update.Checkpoint = t.Checkpoint
	}
	if t.Status == update.Status && t.Note == update.Note && sameCheckpoint(t.Checkpoint, update.Checkpoint) && (!t.AwaitingReport || update.Revision != t.Revision) {
		return false, nil
	}
	if t.Status == "completed" || t.Revision != update.Revision {
		return false, errTaskChanged
	}
	update.Revision++
	t.taskUpdate = update
	t.AwaitingReport = false
	t.TurnEndedAt = nil
	t.CompletionReview = nil
	t.UpdatedAt = time.Now().UTC()
	return true, nil
}

func readAgentTask(dir, projectID, id string) (AgentTask, bool, error) {
	var task AgentTask
	found, err := manifest.Read(filepath.Join(dir, "task-"+id+".json"), &task)
	if err == nil && found && (task.ID != id || task.ProjectID != projectID || !projects.ValidChangeID(task.Writer) ||
		!task.taskStart.valid() || !taskStatusValid(task.Status) || task.Revision == 0 || len(task.Note) > 2048 ||
		task.CreatedAt.IsZero() || task.UpdatedAt.IsZero()) {
		err = errors.New("invalid task record")
	}
	return task, found, err
}

func (d *Desktop) agentTasks(w http.ResponseWriter, r *http.Request) {
	entry, _, ok := d.taskRequestTarget(w, r)
	if !ok {
		return
	}
	status := r.URL.Query().Get("status")
	if status != "" && !taskStatusValid(status) {
		writeAgentError(w, http.StatusBadRequest, "invalid_status")
		return
	}
	tasks, err := d.readProjectTasks(entry, status, r.PathValue("folder"))
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	reports := make([]TaskReport, 0, len(tasks))
	now := time.Now()
	for _, task := range tasks {
		reports = append(reports, task.report(now))
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"project_id": entry.ID, "tasks": reports})
}

func (d *Desktop) agentFolderTask(w http.ResponseWriter, r *http.Request) {
	ws, ok := d.taskWorkspace(w, r)
	if !ok {
		return
	}
	task, err := d.scopedTask(ws.entry, ws.folder.ID, r.PathValue("task"))
	switch err {
	case nil:
		writeAgentJSON(w, http.StatusOK, task.report(time.Now()))
	case errQuestionMissing, errQuestionArguments:
		writeAgentError(w, http.StatusNotFound, "task_not_found")
	default:
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
	}
}

type ProjectTask struct {
	TaskReport
	CanComplete bool                    `json:"can_complete,omitempty"`
	Questions   []agentapi.TaskQuestion `json:"questions,omitempty"`
}

func (d *Desktop) ProjectTasks(id string) ([]ProjectTask, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return nil, err
	}
	tasks, err := d.readProjectTasks(entry, "", "")
	if err != nil {
		return nil, err
	}
	dir := d.projectManifestDir(entry)
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return nil, err
	}
	questions, err := readTaskQuestions(dir, tasks, "")
	if err != nil {
		return nil, err
	}
	rows := make([]ProjectTask, 0, len(tasks))
	now := time.Now()
	for _, task := range tasks {
		rows = append(rows, ProjectTask{TaskReport: task.report(now), CanComplete: task.Status == "working" && task.Writer == writer,
			Questions: questions[task.ID]})
	}
	return rows, nil
}

// CompleteProjectTask lets the person on the originating PC close a report
// even when the agent that held its private key is gone.
func (d *Desktop) CompleteProjectTask(projectID, taskID string, revision uint64, note string) (AgentTask, error) {
	if !projects.ValidID(taskID) || revision == 0 || !validTaskMessage(note) {
		return AgentTask{}, errors.New("작업과 완료 보고를 확인하세요")
	}
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return AgentTask{}, err
	}
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	dir := d.projectManifestDir(entry)
	task, found, err := readAgentTask(dir, entry.Project.ID, taskID)
	if err != nil {
		return AgentTask{}, err
	}
	if !found {
		return AgentTask{}, errors.New("작업을 찾을 수 없습니다")
	}
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return AgentTask{}, err
	}
	if task.Writer != writer {
		return AgentTask{}, errors.New("작업을 등록한 PC에서 완료로 표시할 수 있습니다")
	}
	if changed, err := task.applyUpdate(taskUpdate{Revision: revision, Status: "completed", Note: note}); err != nil || !changed {
		return task, err
	}
	return task, manifest.Write(filepath.Join(dir, "task-"+task.ID+".json"), task)
}

func (d *Desktop) readProjectTasks(entry projects.Entry, status, folderID string) ([]AgentTask, error) {
	dir := d.projectManifestDir(entry)
	ids, err := manifest.RecordIDs(dir, "task-")
	if err != nil {
		return nil, err
	}
	tasks := make([]AgentTask, 0)
	for _, id := range ids {
		task, found, err := readAgentTask(dir, entry.Project.ID, id)
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return nil, err
		}
		if err == nil && found && (status == "" || status == task.Status) && (folderID == "" || task.FolderID == folderID) {
			tasks = append(tasks, task)
		}
	}
	// ReadDir supplies a stable ID order for records with identical timestamps.
	sort.SliceStable(tasks, func(i, j int) bool {
		if tasks[i].Status != tasks[j].Status {
			return tasks[i].Status == "working"
		}
		return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
	})
	return tasks, nil
}

func (d *Desktop) agentWriteTask(w http.ResponseWriter, r *http.Request) {
	entry, workspace, ok := d.taskRequestTarget(w, r)
	if !ok {
		return
	}
	id := r.PathValue("task")
	folderID := r.PathValue("folder")
	if workspace != nil {
		key := r.Header.Get("X-Syncworking-Task-Key")
		if !projects.ValidID(key) {
			writeAgentError(w, http.StatusBadRequest, "invalid_task_key")
			return
		}
		id = manifest.ScopedID("task", folderID, key)
	}
	if !projects.ValidID(id) {
		writeAgentError(w, http.StatusBadRequest, "invalid_task_id")
		return
	}
	var start taskStart
	var provisional bool
	var update taskUpdate
	creating := r.Method == http.MethodPut
	endingTurn := r.Method == http.MethodPost
	if creating {
		assignment, ok := readTaskAssignment(w, r, entry, workspace)
		if !ok {
			return
		}
		start, folderID = assignment.taskStart, assignment.FolderID
		provisional = assignment.Provisional
	} else if endingTurn {
		var observed struct {
			Revision uint64 `json:"revision"`
		}
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &observed) || observed.Revision == 0 {
			writeAgentError(w, http.StatusBadRequest, "invalid_update")
			return
		}
		update.Revision = observed.Revision
	} else if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &update) || !taskStatusValid(update.Status) ||
		update.Revision == 0 || !validTaskMessage(update.Note) || !normalizeCheckpoint(workspace, update.Checkpoint) {
		writeAgentError(w, http.StatusBadRequest, "invalid_update")
		return
	}

	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	dir := d.projectManifestDir(entry)
	task, found, err := readAgentTask(dir, entry.Project.ID, id)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	if !creating && !found {
		writeAgentError(w, http.StatusNotFound, "task_not_found")
		return
	}
	if found && (task.PrivateEdit != (workspace != nil) || (workspace != nil && task.FolderID != folderID)) {
		writeAgentError(w, http.StatusConflict, "task_owned_by_another_agent")
		return
	}
	writer, err := manifest.WriterID(dir)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	if found && task.Writer != writer {
		writeAgentError(w, http.StatusConflict, "task_owned_by_another_device")
		return
	}
	now := time.Now().UTC()
	status := http.StatusOK
	if creating {
		switch {
		case !found:
			task = AgentTask{taskStart: start, ID: id, ProjectID: entry.Project.ID, FolderID: folderID, PrivateEdit: workspace != nil, Provisional: provisional, Device: d.activityDeviceName(),
				Writer: writer, CreatedAt: now, UpdatedAt: now, taskUpdate: taskUpdate{Status: "working", Revision: 1}}
			status = http.StatusCreated
		case task.Provisional && !provisional && task.Status == "working":
			task.taskStart, task.Provisional, task.UpdatedAt = start, false, now
			task.AwaitingReport = false
			task.TurnEndedAt = nil
			task.CompletionReview = nil
			task.Revision++
		case provisional || task.taskStart == start:
			d.writeTaskResult(w, r, status, workspace, task)
			return
		default:
			writeAgentError(w, http.StatusConflict, "task_id_in_use")
			return
		}
	} else if endingTurn {
		// A newer report wins even if it arrives between the hook reading
		// this revision and publishing the end of its turn.
		if task.Status != "working" || task.AwaitingReport || task.Revision != update.Revision {
			d.writeTaskResult(w, r, status, workspace, task)
			return
		}
		task.AwaitingReport = true
		task.TurnEndedAt = &now
	} else if changed, err := task.applyUpdate(update); err != nil {
		writeAgentError(w, http.StatusConflict, "task_changed")
		return
	} else if !changed {
		d.writeTaskResult(w, r, status, workspace, task)
		return
	}
	if err := manifest.Write(filepath.Join(dir, "task-"+id+".json"), task); err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	d.writeTaskResult(w, r, status, workspace, task)
}
