package desktop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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
	bound := func() bool {
		current, problem := d.resolveTaskWorkspace(ws.workingDir)
		return problem == nil && current.entry.ID == ws.entry.ID && current.folder.ID == ws.folder.ID && current.folder.Path == ws.folder.Path
	}
	if !bound() {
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
	q = current
	source := "Syncworking"
	answer := fmt.Sprintf("Last report · %s · #%d · %s", task.Status, task.Revision, task.UpdatedAt.Format(time.RFC3339))
	if task.AwaitingReport {
		answer += "\nThe reporting turn ended. A result or progress update is pending."
	} else if task.report(time.Now()).NeedsConfirmation {
		answer += "\nNo recent progress report. Current activity is unconfirmed."
	}
	if task.Note != "" {
		answer += "\n" + task.Note
	}
	if q.Kind != "status" {
		source, answer, err = r.askLocalAgent(ctx, ws, q, task)
		if err != nil || answer == "" {
			return err
		}
	}
	if ctx.Err() != nil || !bound() {
		return ctx.Err()
	}
	// A status report may already contain a full-length progress note.
	for len(answer) > 2048 {
		_, n := utf8.DecodeLastRuneInString(answer)
		answer = answer[:len(answer)-n]
	}
	_, err = d.recordAnswer(ws.entry, ws.folder.ID, agentapi.AnswerTask{QuestionID: q.ID, Answer: answer}, answerOrigin{name: source, revision: task.Revision})
	return err
}

func (r *folderReceiver) askLocalAgent(ctx context.Context, ws *taskWorkspace, q agentapi.TaskQuestion, task AgentTask) (string, string, error) {
	dir := filepath.Join(filepath.Dir(r.desktop.projectManifestDir(ws.entry)), "receiver", ws.folder.ID)
	path := filepath.Join(dir, "question-"+q.ID+".json")
	var attempt answerAttempt
	found, err := manifest.Read(path, &attempt)
	if err != nil || (found && attempt.Revision == task.Revision && (attempt.RetryAt.IsZero() || time.Now().Before(attempt.RetryAt))) {
		return "", "", err
	}
	// Prefer the original agent when installed. Include public task fields only.
	agents := r.agentsFor(task)
	packet := map[string]any{"question": q.Question, "title": task.Title, "status": task.Status, "paths": task.Scope, "latest_report": task.Note, "checkpoint": task.Checkpoint, "revision": task.Revision, "updated_at": task.UpdatedAt, "needs_confirmation": task.report(time.Now()).NeedsConfirmation}
	attempt = answerAttempt{Revision: task.Revision, RetryAt: time.Now().Add(5 * time.Minute)}
	for _, a := range agents {
		reply, err := a.Run(ctx, "Answer the question using the original task's recorded evidence. If the record is insufficient, output exactly NEEDS_AGENT.", packet)
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		if err != nil || !validTaskMessage(reply) {
			continue
		}
		if strings.TrimSpace(reply) != "NEEDS_AGENT" {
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
