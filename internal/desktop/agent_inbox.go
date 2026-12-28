package desktop

import (
	"context"
	"net/http"
	"time"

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
	if r.URL.Query().Get("resources") == "true" {
		inbox.ResourceHint = d.shortageHint(ws, d.load.Recent(time.Now()).Short())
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
	work, err := d.listWork(ws.entry)
	if err != nil {
		return inbox, err
	}
	session := d.handoffSession(ws)
	session.Entries = work.files
	jobs, err := session.List(ctx, handoff.Filter{LocalOnly: true})
	if err != nil {
		return inbox, err
	}
	// Results stay for three days, so a PC also finds them after a weekend.
	since := time.Now().Add(-72 * time.Hour)
	for _, j := range jobs.Handoffs {
		if !finishedHandoff(j) || j.UpdatedAt.After(since) {
			inbox.AddHandoff(j)
		}
	}
	tasks, err := work.tasks("", ws.folder.ID)
	if err != nil {
		return inbox, err
	}
	questions, err := work.taskQuestions(tasks)
	for _, q := range questions {
		if q.task.Writer == writer && needsOwnerAnswer(q.TaskQuestion, q.task) {
			inbox.AddQuestion("question", q.TaskQuestion)
		}
		// Nobody waits for the answer to an automatic check.
		if q.writer == writer && !q.Automatic && q.Answer != nil && (q.Answer.AnsweredAt.After(since) || q.AskedAt.After(since)) {
			inbox.AddQuestion("answer", q.TaskQuestion)
		}
	}
	return inbox, err
}
