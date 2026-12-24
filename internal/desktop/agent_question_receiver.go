package desktop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

type answerAttempt struct {
	Revision uint64
	RetryAt  time.Time // Zero waits for new evidence or an interactive answer.
}

func (r *folderReceiver) answer(ctx context.Context, ws *taskWorkspace, q agentapi.TaskQuestion) error {
	d := r.desktop
	if d.stillShared(ws) != nil {
		return nil
	}
	task, err := d.scopedTask(ws.entry, ws.folder.ID, q.TaskID)
	if err != nil {
		return err
	}
	dir := d.projectManifestDir(ws.entry)
	writer, err := manifest.LocalWriterID(dir)
	if err != nil || task.Writer != writer {
		return err
	}
	stored, found, err := readQuestion(dir, q.ID)
	if err != nil || !found || stored.TaskID != task.ID {
		return err
	}
	current, err := questionWithAnswer(dir, stored, task)
	if err != nil || current.Answer != nil {
		return err
	}
	origin := answerOrigin{revision: task.Revision}
	var answer string
	if current.Kind == "status" {
		origin.name, origin.report = "Syncworking", agentapi.StatusReport{Status: task.Status, UpdatedAt: task.UpdatedAt, Note: task.Note}
		answer, origin.code = task.lastReport(time.Now())
	} else {
		origin.name, answer, err = r.askLocalAgent(ctx, ws, current, task)
		if err != nil || answer == "" {
			return err
		}
	}
	if ctx.Err() != nil || d.stillShared(ws) != nil {
		return ctx.Err()
	}
	// A status report may already contain a full-length progress note.
	reply := agentapi.AnswerTask{QuestionID: q.ID, Answer: agentworker.Shorten(answer)}
	_, err = d.recordAnswer(ws.entry, ws.folder.ID, reply, origin)
	return err
}

// lastReport describes a task for an agent. The code tells the window which
// sentence to show in the person's language.
func (task AgentTask) lastReport(now time.Time) (text, code string) {
	text, code = fmt.Sprintf("Last report · %s · #%d · %s", task.Status, task.Revision, task.UpdatedAt.Format(time.RFC3339)), "last_report"
	if task.AwaitingReport {
		text, code = text+"\nThe reporting turn ended. A result or progress update is pending.", "report_awaited"
	} else if task.report(now).NeedsConfirmation {
		text, code = text+"\nNo recent progress report. Current activity is unconfirmed.", "report_unconfirmed"
	}
	if task.Note != "" {
		text += "\n" + task.Note
	}
	return text, code
}

func (r *folderReceiver) askLocalAgent(ctx context.Context, ws *taskWorkspace, q agentapi.TaskQuestion, task AgentTask) (string, string, error) {
	dir := filepath.Join(filepath.Dir(r.desktop.projectManifestDir(ws.entry)), "receiver", ws.folder.ID)
	path := filepath.Join(dir, "question-"+q.ID+".json")
	attempt, found, err := manifest.ReadIntact[answerAttempt](path)
	if err != nil || (found && attempt.Revision == task.Revision && (attempt.RetryAt.IsZero() || time.Now().Before(attempt.RetryAt))) {
		return "", "", err
	}
	// Prefer the original agent when installed. Include public task fields only.
	agents := r.agentsFor(task)
	packet := map[string]any{"question": q.Question, "title": task.Title, "status": task.Status, "paths": task.Scope, "latest_report": task.Note, "checkpoint": task.Checkpoint, "revision": task.Revision, "updated_at": task.UpdatedAt, "needs_confirmation": task.report(time.Now()).NeedsConfirmation}
	attempt = answerAttempt{Revision: task.Revision, RetryAt: time.Now().Add(5 * time.Minute)}
	for _, a := range agents {
		reply, err := a.Text(ctx, "Answer the question using the original task's recorded evidence. If the record is insufficient, output exactly NEEDS_AGENT.", packet)
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		if err != nil {
			continue
		}
		if !strings.Contains(reply, "NEEDS_AGENT") {
			return a.Name, reply, nil
		}
		attempt.RetryAt = time.Time{}
		break
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	return "", "", atomicfile.WriteJSON(path, attempt)
}

func (r *folderReceiver) agentsFor(task AgentTask) []agentworker.Agent {
	agents := slices.Clone(r.agents)
	label := strings.ToLower(task.Agent)
	if i := slices.IndexFunc(agents, func(a agentworker.Agent) bool { return strings.Contains(label, a.Name) }); i > 0 {
		agents[0], agents[i] = agents[i], agents[0]
	}
	return agents
}
