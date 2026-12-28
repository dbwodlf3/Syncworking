package desktop

import (
	"cmp"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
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
	Solo             bool                  `json:"solo,omitempty"`
	Profile          handoff.AgentProfile  `json:"profile,omitzero"`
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

	// The agent works in a Git worktree of its own, so its changes are not in
	// the shared folder until they are merged there.
	InUnsharedWorktree bool `json:"in_unshared_worktree,omitempty"`
}

type TaskReport struct {
	AgentTask
	Delegation        *agentapi.SessionPolicy  `json:"delegation,omitempty"`
	NeedsConfirmation bool                     `json:"needs_confirmation,omitempty"`
	Overlaps          []agentapi.ScopeMatch    `json:"overlaps,omitzero"`
	FileConflicts     *agentapi.ScopeConflicts `json:"file_conflicts,omitempty"`
}

func (task AgentTask) report(now time.Time) TaskReport {
	result := TaskReport{AgentTask: task}
	if task.Status != "working" {
		return result
	}
	result.CompletionReview = task.standingReview(now)
	switch {
	case task.placeholder():
		result.NeedsConfirmation = task.placeholderExpired(now)
	case result.CompletionReview != nil:
		result.NeedsConfirmation = result.CompletionReview.Outcome == "unknown"
	default:
		result.NeedsConfirmation = task.AwaitingReport || now.Sub(task.UpdatedAt) >= 24*time.Hour
	}
	return result
}

// standingReview is the owner's answer while it still describes the open task.
// It covers the time until the next turn ends. "Working" also ages in a day.
func (task AgentTask) standingReview(now time.Time) *taskCompletionReview {
	review := task.CompletionReview
	if review == nil || review.TaskRevision != task.Revision ||
		(task.TurnEndedAt != nil && task.TurnEndedAt.After(review.AnsweredAt)) ||
		(review.Outcome == "working" && now.Sub(review.AnsweredAt) >= 24*time.Hour) {
		return nil
	}
	return review
}

// The task hook registers a placeholder when an agent starts to work without
// a report. Nobody can verify one that never received any text.
func (task AgentTask) placeholder() bool {
	return task.Status == "working" && task.Provisional && task.Note == ""
}

// A late report can still follow for half an hour after the turn. A session
// that was lost before its turn ended leaves the placeholder for a day.
func (task AgentTask) placeholderExpired(now time.Time) bool {
	last, wait := task.UpdatedAt, 24*time.Hour
	if task.AwaitingReport && task.TurnEndedAt != nil {
		last, wait = *task.TurnEndedAt, 30*time.Minute
	}
	return task.placeholder() && now.Sub(last) >= wait
}

// claims lists the paths that an open report covers, including files that its
// owner had to change outside the planned scope.
func (task AgentTask) claims() []string {
	var named, paths []string
	if !task.Provisional {
		named = strings.Split(task.Scope, "\n")
	}
	if task.Checkpoint != nil {
		named = append(named, task.Checkpoint.ChangedPaths...)
	}
	for _, path := range named {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

func (s taskStart) valid() bool {
	return projects.ValidLabel(s.Agent) && projects.ValidLabel(s.Title) &&
		strings.TrimSpace(s.Scope) != "" && len(s.Scope) <= 1024
}

type taskAssignment struct {
	taskStart
	Solo        bool                 `json:"solo,omitempty"`
	Profile     handoff.AgentProfile `json:"profile,omitzero"`
	FolderID    string               `json:"folder_id,omitempty"`
	Provisional bool                 `json:"provisional,omitempty"`
	worktree    bool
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
			Solo        bool                 `json:"solo,omitempty"`
			Profile     handoff.AgentProfile `json:"profile,omitzero"`
			Agent       string               `json:"agent"`
			Title       string               `json:"title"`
			Paths       []string             `json:"paths"`
			Provisional bool                 `json:"provisional,omitempty"`
		}
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &input) {
			writeAgentError(w, http.StatusBadRequest, "invalid_task")
			return taskAssignment{}, false
		}
		scope, worktree, ok := workspace.taskScope(input.Paths)
		if !ok {
			writeAgentError(w, http.StatusBadRequest, "invalid_workspace_paths")
			return taskAssignment{}, false
		}
		assignment.taskStart = taskStart{Agent: input.Agent, Title: input.Title, Scope: scope}
		assignment.Profile = input.Profile
		assignment.Solo = input.Solo
		assignment.FolderID = workspace.folder.ID
		assignment.Provisional, assignment.worktree = input.Provisional, worktree
	}
	if !assignment.Profile.Valid() {
		writeAgentError(w, http.StatusBadRequest, "invalid_agent_profile")
		return taskAssignment{}, false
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

var (
	errTaskMissing   = errors.New("작업을 찾을 수 없습니다")
	errTaskChanged   = errors.New("작업 보고가 변경되었습니다. 최신 상태를 확인하세요")
	errTaskNote      = errors.New("작업과 완료 보고를 확인하세요")
	errTaskElsewhere = errors.New("작업을 등록한 PC에서 완료로 표시할 수 있습니다")
)

func (t *AgentTask) applyUpdate(update taskUpdate) (bool, error) {
	if update.Checkpoint == nil {
		update.Checkpoint = t.Checkpoint
	}
	// An equal report at the current revision is news: the work still goes on.
	if t.Status == update.Status && t.Note == update.Note && sameCheckpoint(t.Checkpoint, update.Checkpoint) &&
		(t.Status == "completed" || update.Revision < t.Revision) {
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

// readAgentTask treats a damaged record as missing, so its owner can register
// the work again. The questions, answers and closures follow the same rule.
func readAgentTask(dir, projectID, id string) (AgentTask, bool, error) {
	task, found, err := manifest.ReadIntact[AgentTask](filepath.Join(dir, "task-"+id+".json"))
	return task, found && task.ID == id && task.ProjectID == projectID && projects.ValidChangeID(task.Writer) &&
		task.taskStart.valid() && taskStatusValid(task.Status) && task.Revision != 0 && len(task.Note) <= 2048 &&
		!task.CreatedAt.IsZero() && !task.UpdatedAt.IsZero(), err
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
	work, err := d.listWork(entry)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	tasks, err := work.tasks(status, r.PathValue("folder"))
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
		return
	}
	reports := make([]TaskReport, 0, len(tasks))
	now := time.Now()
	for _, task := range tasks {
		reports = append(reports, task.report(now))
	}
	writeListPage(w, r, entry.ID, "tasks", reports)
}

func writeListPage[T any](w http.ResponseWriter, r *http.Request, projectID, key string, rows []T) {
	var page agentapi.ListPage
	valid := true
	for name, field := range map[string]*int{"limit": &page.Limit, "offset": &page.Offset} {
		if value := r.URL.Query().Get(name); value != "" {
			number, err := strconv.Atoi(value)
			*field, valid = number, valid && err == nil
		}
	}
	rows, shown, ok := agentapi.Page(rows, page)
	if !valid || !ok {
		writeAgentError(w, http.StatusBadRequest, "invalid_list_range")
		return
	}
	writeAgentJSON(w, http.StatusOK, map[string]any{"project_id": projectID, key: rows, "offset": shown.Offset, "total": shown.Total})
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
		d.writeMissingTask(w, r, ws.entry)
	default:
		writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
	}
}

// CompleteProjectTask lets the person on the originating PC close a report
// even when the agent that held its private key is gone.
func (d *Desktop) CompleteProjectTask(projectID, taskID string, revision uint64, note string) (AgentTask, error) {
	if !projects.ValidID(taskID) || revision == 0 || !validTaskMessage(note) {
		return AgentTask{}, errTaskNote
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
		return AgentTask{}, errTaskMissing
	}
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return AgentTask{}, err
	}
	if task.Writer != writer {
		return AgentTask{}, errTaskElsewhere
	}
	if changed, err := task.applyUpdate(taskUpdate{Revision: revision, Status: "completed", Note: note}); err != nil || !changed {
		return task, err
	}
	return task, manifest.Write(filepath.Join(dir, "task-"+task.ID+".json"), task)
}

// A work listing lives for one API request or receiver pass. It shares only
// directory entries. Changes to tasks and permissions still reread their files.
type workListing struct {
	desktop *Desktop
	entry   projects.Entry
	dir     string
	files   *manifest.Listing
}

func (d *Desktop) listWork(entry projects.Entry) (workListing, error) {
	dir := d.projectManifestDir(entry)
	files, err := manifest.ReadListing(dir)
	return workListing{d, entry, dir, files}, err
}

func (w workListing) tasks(status, folderID string) ([]AgentTask, error) {
	records, err := w.desktop.taskRecords.From(w.files, "task-", func(id string) (AgentTask, bool, error) {
		return readAgentTask(w.dir, w.entry.Project.ID, id)
	})
	if err != nil {
		return nil, err
	}
	closures, err := w.taskClosures()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	// The cache returns a fresh slice. Compact it in place instead of copying
	// the entire task history a second time.
	tasks := records[:0]
	for _, task := range records {
		task = closures[task.ID].apply(task, now)
		if (status == "" || status == task.Status) && (folderID == "" || task.FolderID == folderID) {
			tasks = append(tasks, task)
		}
	}
	// The records have a stable ID order for identical timestamps.
	slices.SortStableFunc(tasks, func(a, b AgentTask) int {
		return cmp.Or(openFirst(a.finished(), b.finished()), b.UpdatedAt.Compare(a.UpdatedAt))
	})
	return tasks, nil
}

func (d *Desktop) agentWriteTask(w http.ResponseWriter, r *http.Request) {
	entry, workspace, ok := d.taskRequestTarget(w, r)
	if !ok {
		return
	}
	id := r.PathValue("task")
	if workspace != nil {
		key := r.Header.Get("X-Syncworking-Task-Key")
		if !projects.ValidID(key) {
			writeAgentError(w, http.StatusBadRequest, "invalid_task_key")
			return
		}
		id = manifest.ScopedID("task", workspace.folder.ID, key)
	}
	if !projects.ValidID(id) {
		writeAgentError(w, http.StatusBadRequest, "invalid_task_id")
		return
	}
	var start taskAssignment
	var update taskUpdate
	switch r.Method {
	case http.MethodPut:
		if start, ok = readTaskAssignment(w, r, entry, workspace); !ok {
			return
		}
	case http.MethodPost: // The agent's turn ended.
		var observed struct {
			Revision uint64 `json:"revision"`
		}
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &observed) || observed.Revision == 0 {
			writeAgentError(w, http.StatusBadRequest, "invalid_update")
			return
		}
		update.Revision = observed.Revision
	default:
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &update) || !taskStatusValid(update.Status) || update.Revision == 0 || !validTaskMessage(update.Note) {
			writeAgentError(w, http.StatusBadRequest, "invalid_update")
			return
		}
		if !normalizeCheckpoint(workspace, update.Checkpoint) {
			writeAgentError(w, http.StatusBadRequest, "invalid_checkpoint")
			return
		}
	}
	task, status, code := d.changeTask(entry, workspace, id, start, update)
	switch code {
	case "":
		if workspace != nil && start.Solo && task.Solo && !task.finished() {
			d.coordinationMu.Lock()
			err := stopChildren(r.Context(), d.handoffSession(workspace), task.ID)
			d.coordinationMu.Unlock()
			if err != nil {
				writeAgentError(w, http.StatusInternalServerError, "cluster_unavailable")
				return
			}
		}
		d.writeTaskResult(w, r, status, workspace, task)
	case "task_not_found":
		d.writeMissingTask(w, r, entry)
	default:
		writeAgentError(w, status, code)
	}
}

// changeTask stores a registration, an update or, without a status, the end of
// a turn. The lock covers this record only. The response also reads others.
func (d *Desktop) changeTask(entry projects.Entry, ws *taskWorkspace, id string, start taskAssignment, update taskUpdate) (AgentTask, int, string) {
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	dir := d.projectManifestDir(entry)
	task, found, err := readAgentTask(dir, entry.Project.ID, id)
	if err != nil {
		return task, http.StatusInternalServerError, "task_store_unavailable"
	}
	starting := start.Agent != ""
	if !starting && !found {
		return task, http.StatusNotFound, "task_not_found"
	}
	if found && (task.PrivateEdit != (ws != nil) || (ws != nil && task.FolderID != ws.folder.ID)) {
		return task, http.StatusConflict, "task_owned_by_another_agent"
	}
	writer, err := manifest.WriterID(dir)
	if err != nil {
		return task, http.StatusInternalServerError, "task_store_unavailable"
	}
	if found && task.Writer != writer {
		return task, http.StatusConflict, "task_owned_by_another_device"
	}
	now := time.Now().UTC()
	status := http.StatusOK
	if start.Profile == (handoff.AgentProfile{}) {
		start.Profile = task.Profile // A retry from an older client keeps the public identity.
	}
	start.Solo = start.Solo || task.Solo
	same := !task.Provisional && task.taskStart == start.taskStart && task.Profile == start.Profile && task.Solo == start.Solo && task.InUnsharedWorktree == start.worktree
	switch {
	case !found:
		task = AgentTask{taskStart: start.taskStart, ID: id, ProjectID: entry.Project.ID, FolderID: start.FolderID, PrivateEdit: ws != nil, Provisional: start.Provisional, InUnsharedWorktree: start.worktree,
			Profile: start.Profile, Solo: start.Solo, Writer: writer, CreatedAt: now, UpdatedAt: now, taskUpdate: taskUpdate{Status: "working", Revision: 1}}
		status = http.StatusCreated
	case starting && (start.Provisional || (same && !task.report(now).NeedsConfirmation)):
		return task, status, "" // A repeated request.
	case starting && (task.Status != "working" || (ws == nil && !same)):
		return task, http.StatusConflict, "task_id_in_use"
	case starting: // Its owner resumes it, names a placeholder or changes the title and paths.
		task.taskStart, task.InUnsharedWorktree, task.Provisional, task.UpdatedAt = start.taskStart, start.worktree, false, now
		task.Profile = start.Profile
		task.Solo = start.Solo
		task.AwaitingReport, task.TurnEndedAt, task.CompletionReview = false, nil, nil
		task.Revision++
	case update.Status == "":
		// A newer report wins even if it arrives between the hook reading
		// this revision and publishing the end of its turn.
		if task.Status != "working" || task.Revision != update.Revision {
			return task, status, ""
		}
		task.AwaitingReport, task.TurnEndedAt = true, &now
	default:
		if changed, err := task.applyUpdate(update); err != nil {
			return task, http.StatusConflict, "task_changed"
		} else if !changed {
			return task, status, ""
		}
	}
	task.Device = d.activityDeviceName() // The PC can have a new name by now.
	if err := manifest.Write(filepath.Join(dir, "task-"+id+".json"), task); err != nil {
		return task, http.StatusInternalServerError, "task_store_unavailable"
	}
	return task, status, ""
}
