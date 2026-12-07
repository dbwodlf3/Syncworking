package desktop

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type taskStart struct {
	Agent string `json:"agent"`
	Title string `json:"title"`
	Scope string `json:"scope"`
}

type taskUpdate struct {
	Revision uint64 `json:"revision"`
	Status   string `json:"status"`
	Note     string `json:"note"`
}

type AgentTask struct {
	taskStart
	taskUpdate
	ID          string    `json:"id"`
	ProjectID   string    `json:"shared_project_id"`
	FolderID    string    `json:"folder_id,omitempty"`
	PrivateEdit bool      `json:"private_edit,omitempty"`
	Writer      string    `json:"writer_id"`
	Device      string    `json:"device"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (s taskStart) valid() bool {
	return projects.ValidLabel(s.Agent) && projects.ValidLabel(s.Title) &&
		strings.TrimSpace(s.Scope) != "" && len(s.Scope) <= 1024
}

type taskAssignment struct {
	taskStart
	FolderID string `json:"folder_id,omitempty"`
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
			Agent string   `json:"agent"`
			Title string   `json:"title"`
			Paths []string `json:"paths"`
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
	}
	if !assignment.valid() {
		writeAgentError(w, http.StatusBadRequest, "invalid_task")
		return taskAssignment{}, false
	}
	return assignment, true
}

func taskStatusValid(status string) bool {
	return status == "working" || status == "completed"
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
	writeAgentJSON(w, http.StatusOK, map[string]any{"project_id": entry.ID, "tasks": tasks})
}

func (d *Desktop) ProjectTasks(id string) ([]AgentTask, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return nil, err
	}
	return d.readProjectTasks(entry, "", "")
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
	var update taskUpdate
	creating := r.Method == http.MethodPut
	if creating {
		assignment, ok := readTaskAssignment(w, r, entry, workspace)
		if !ok {
			return
		}
		start, folderID = assignment.taskStart, assignment.FolderID
	} else if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &update) || !taskStatusValid(update.Status) ||
		update.Revision == 0 || strings.TrimSpace(update.Note) == "" || len(update.Note) > 2048 {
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
		if found {
			if task.taskStart != start {
				writeAgentError(w, http.StatusConflict, "task_id_in_use")
			} else {
				writeAgentJSON(w, status, task)
			}
			return
		}
		task = AgentTask{taskStart: start, ID: id, ProjectID: entry.Project.ID, FolderID: folderID, PrivateEdit: workspace != nil, Device: d.activityDeviceName(),
			Writer: writer, CreatedAt: now, taskUpdate: taskUpdate{Status: "working", Revision: 1}}
		status = http.StatusCreated
	} else {
		if task.Status == update.Status && task.Note == update.Note {
			writeAgentJSON(w, status, task)
			return
		}
		if task.Status == "completed" || task.Revision != update.Revision {
			writeAgentError(w, http.StatusConflict, "task_changed")
			return
		}
		update.Revision++
		task.taskUpdate = update
	}
	task.UpdatedAt = now
	if err := manifest.Write(filepath.Join(dir, "task-"+id+".json"), task); err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	writeAgentJSON(w, status, task)
}
