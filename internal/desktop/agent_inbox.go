package desktop

import (
	"context"
	"net/http"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func (d *Desktop) agentInbox(w http.ResponseWriter, r *http.Request) {
	ws, ok := d.taskWorkspace(w, r)
	if !ok {
		return
	}
	inbox, err := d.folderInbox(r.Context(), ws)
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "inbox_unavailable")
		return
	}
	writeAgentJSON(w, http.StatusOK, inbox)
}

func (d *Desktop) folderInbox(ctx context.Context, ws *taskWorkspace) (agentapi.WorkInbox, error) {
	inbox := agentapi.WorkInbox{Notices: []agentapi.WorkNotice{}}
	dir := d.projectManifestDir(ws.entry)
	writer, err := manifest.LocalWriterID(dir)
	if err != nil || writer == "" {
		return inbox, err
	}
	jobs, err := handoff.OpenCatalog(dir, ws.folder.ID).List(ctx, handoff.Filter{LocalOnly: true})
	if err != nil {
		return inbox, err
	}
	for _, j := range jobs.Handoffs {
		inbox.AddHandoff(j)
	}
	tasks, err := d.readProjectTasks(ws.entry, "", ws.folder.ID)
	if err != nil {
		return inbox, err
	}
	err = visitTaskQuestions(ctx, dir, tasks, "", func(task AgentTask, askedBy string, q agentapi.TaskQuestion) {
		if task.Writer == writer && needsOwnerAnswer(q, task) {
			inbox.AddQuestion("question", q)
		}
		if askedBy == writer && q.Answer != nil {
			inbox.AddQuestion("answer", q)
		}
	})
	return inbox, err
}
