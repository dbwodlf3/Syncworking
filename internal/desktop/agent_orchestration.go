package desktop

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func sessionCommand[In, Out any](d *Desktop, run func(*Desktop, context.Context, *taskWorkspace, In) (Out, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, ok := d.taskWorkspace(w, r)
		if !ok {
			return
		}
		var input In
		if !decodeAgentBody(w, r, 128<<10, &input) {
			writeAgentError(w, http.StatusBadRequest, "invalid_arguments")
			return
		}
		result, err := run(d, r.Context(), ws, input)
		if err != nil {
			var problem *handoff.Rejection
			if errors.As(err, &problem) {
				writeAgentRefusal(w, handoffStatus(problem.Kind), "handoff_rejected", problem.Message)
			} else {
				writeAgentError(w, http.StatusInternalServerError, "cluster_unavailable")
			}
			return
		}
		writeAgentJSON(w, http.StatusOK, result)
	}
}

// A plan is a public explanation, separate from the lead's task revision.
// Adding a branch must not break the agent's next update_task.
type sessionDecision struct {
	Writer string    `json:"writer"`
	TaskID string    `json:"task_id"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

func decisionPath(dir, id string) string { return filepath.Join(dir, "coordination-"+id+".json") }
func decisionOf(dir string, t AgentTask) string {
	if t.Solo {
		return "solo"
	}
	var record sessionDecision
	if found, err := manifest.Read(decisionPath(dir, t.ID), &record); err == nil && found && record.Writer == t.Writer && record.TaskID == t.ID {
		return record.Reason
	}
	return ""
}

func (d *Desktop) sessionOwner(ws *taskWorkspace, key string) (AgentTask, error) {
	denied := &handoff.Rejection{Kind: handoff.Conflict, Message: "use the private key of your task in this folder on its originating PC"}
	if !projects.ValidID(key) {
		return AgentTask{}, denied
	}
	dir := d.projectManifestDir(ws.entry)
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return AgentTask{}, err
	}
	t, err := d.scopedTask(ws.entry, ws.folder.ID, manifest.ScopedID("task", ws.folder.ID, key))
	if err != nil || writer == "" || t.Writer != writer || !t.PrivateEdit {
		return AgentTask{}, denied
	}
	return t, nil
}

func (d *Desktop) orchestrate(ctx context.Context, ws *taskWorkspace, in handoff.Orchestrate) (handoff.Distribution, error) {
	d.coordinationMu.Lock()
	defer d.coordinationMu.Unlock()
	var out handoff.Distribution
	root, err := d.sessionOwner(ws, in.TaskKey)
	if err != nil {
		return out, err
	}
	if root.finished() || root.Provisional || root.InUnsharedWorktree {
		return out, &handoff.Rejection{Kind: handoff.Conflict, Message: "start a named open task in the shared folder before delegating"}
	}
	settings, err := d.readSessionSettings(ws.entry.ID, ws.folder.ID)
	if err != nil {
		return out, err
	}
	dir := d.projectManifestDir(ws.entry)
	owner := handoff.SessionOwner{ID: root.ID, Title: root.Title, Agent: root.Agent, Profile: root.Profile, Limit: settings.Limit,
		Enabled: settings.Auto, Solo: decisionOf(dir, root) == "solo", AllowHelpers: settings.Helpers}
	s := d.handoffSession(ws)
	// Check the same live task and policy while the handoff writer lock is
	// held. It may have finished while the inputs were being fingerprinted.
	allowed := s.SessionPolicy
	s.SessionPolicy = func(link *handoff.SessionLink) bool {
		task, err := d.sessionOwner(ws, in.TaskKey)
		return err == nil && task.Status == "working" && !task.Solo && !task.InUnsharedWorktree && allowed(link)
	}
	out, err = s.Orchestrate(ctx, owner, in)
	if err != nil || in.Preview {
		return out, err
	}
	if err = d.stillShared(ws); err != nil {
		return out, err
	}
	if err := manifest.Write(decisionPath(dir, root.ID), sessionDecision{Writer: root.Writer, TaskID: root.ID, Reason: out.Reason, At: time.Now().UTC()}); err != nil {
		return out, err
	}
	if in.Mode == "solo" {
		return out, stopChildren(ctx, s, root.ID)
	}
	return out, nil
}

// Keep the lead's next update_task revision valid while the human takes a
// task out of automatic mode. Stop only managed children from this PC.
func (d *Desktop) KeepTaskSolo(project, folder, id string, revision uint64) error {
	d.coordinationMu.Lock()
	defer d.coordinationMu.Unlock()
	s, err := d.projectHandoffSession(project, folder)
	if err != nil {
		return err
	}
	entry, err := d.registry().Read(project)
	if err != nil {
		return err
	}
	dir := d.projectManifestDir(entry)
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return err
	}
	root, err := d.scopedTask(entry, folder, id)
	if err != nil || root.Writer != writer || writer == "" || !root.PrivateEdit {
		return errTaskElsewhere
	}
	if root.Revision != revision || root.finished() {
		return errTaskChanged
	}
	if err := manifest.Write(decisionPath(dir, id), sessionDecision{Writer: writer, TaskID: id, Reason: "solo", At: time.Now().UTC()}); err != nil {
		return err
	}
	return stopChildren(context.Background(), s, id)
}

func stopChildren(ctx context.Context, s *handoff.Session, id string) error {
	jobs, err := s.List(ctx, handoff.Filter{LocalOnly: true})
	if err != nil {
		return err
	}
	var errs []error
	for _, j := range jobs.Handoffs {
		if j.LocalRequester && j.Session != nil && j.Session.ParentID == id && j.Session.Depth == 1 && !finishedHandoff(j) {
			if err := s.CancelLocal(j.ID); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (d *Desktop) controlSessions(ctx context.Context, ws *taskWorkspace, in handoff.SessionControl) (handoff.List, error) {
	d.coordinationMu.Lock()
	defer d.coordinationMu.Unlock()
	task, err := d.sessionOwner(ws, in.TaskKey)
	if err != nil {
		return handoff.List{}, err
	}
	return d.handoffSession(ws).ManageSessions(ctx, task.ID, in)
}
