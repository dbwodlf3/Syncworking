package desktop

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// The asking PC owns the question file. The originating PC records ordinary
// replies separately and completion verdicts in the task's atomic update.
type storedQuestion struct {
	agentapi.QuestionMessage
	Writer string `json:"writer_id"`
}

type storedAnswer struct {
	agentapi.TaskAnswer
	QuestionID string `json:"question_id"`
	Writer     string `json:"writer_id"`
}

var (
	errQuestionArguments = errors.New("supply a valid ID and a message of 1 to 2048 UTF-8 bytes")
	errQuestionMissing   = errors.New("the task or question has not arrived in this shared folder")
	errQuestionOwner     = errors.New("only the PC that registered the task can answer")
	errAlreadyAnswered   = errors.New("this question already has a different answer")
	errCompletionAnswer  = errors.New("a completion check requires its current task_revision, a completed, working, or unknown outcome, and a verified result or reason")
)

func validTaskMessage(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 2048
}

func readQuestion(dir, id string) (storedQuestion, bool, error) {
	var q storedQuestion
	found, err := manifest.Read(filepath.Join(dir, "question-"+id+".json"), &q)
	if err == nil && found && (q.ID != id || !projects.ValidID(q.TaskID) || !projects.ValidChangeID(q.Writer) ||
		q.AskedAt.IsZero() || !validTaskMessage(q.Question)) {
		err = errors.New("invalid task question record")
	}
	return q, found, err
}

func questionWithAnswer(dir string, q storedQuestion, task AgentTask) (agentapi.TaskQuestion, error) {
	view := agentapi.TaskQuestion{QuestionMessage: q.QuestionMessage}
	if q.Kind == "completion" {
		if q.TaskRevision == 0 || q.ID != completionQuestionID(task.ID, q.Writer, q.TaskRevision) {
			return view, errQuestionArguments
		}
		view.Answer = completionAnswer(task, q.TaskRevision)
		return view, nil
	}
	var answer storedAnswer
	found, err := manifest.Read(filepath.Join(dir, "answer-"+q.ID+".json"), &answer)
	if err == nil && found {
		if answer.Writer != task.Writer || answer.QuestionID != q.ID || answer.AnsweredAt.IsZero() || !validTaskMessage(answer.Text) {
			return view, errors.New("invalid task answer record")
		}
		view.Answer = &answer.TaskAnswer
	}
	return view, err
}

func readTaskQuestions(dir string, tasks []AgentTask, askedBy string) (map[string][]agentapi.TaskQuestion, error) {
	result := make(map[string][]agentapi.TaskQuestion)
	err := visitTaskQuestions(context.Background(), dir, tasks, askedBy, func(task AgentTask, _ string, q agentapi.TaskQuestion) {
		result[task.ID] = append(result[task.ID], q)
	})
	if err != nil {
		return nil, err
	}
	for _, questions := range result {
		sort.SliceStable(questions, func(i, j int) bool { return questions[i].AskedAt.Before(questions[j].AskedAt) })
	}
	return result, nil
}

func visitTaskQuestions(ctx context.Context, dir string, tasks []AgentTask, askedBy string, visit func(AgentTask, string, agentapi.TaskQuestion)) error {
	if len(tasks) == 0 {
		return nil
	}
	allowed := make(map[string]AgentTask, len(tasks))
	for _, task := range tasks {
		allowed[task.ID] = task
	}
	ids, err := manifest.RecordIDs(dir, "question-")
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		q, found, err := readQuestion(dir, id)
		if task, ok := allowed[q.TaskID]; err == nil && found && ok && (askedBy == "" || q.Writer == askedBy) {
			var row agentapi.TaskQuestion
			row, err = questionWithAnswer(dir, q, task)
			if err == nil {
				visit(task, q.Writer, row)
			}
		}
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return err
		}
	}
	return nil
}

func (d *Desktop) scopedTask(entry projects.Entry, folderID, id string) (AgentTask, error) {
	if !projects.ValidID(id) {
		return AgentTask{}, errQuestionArguments
	}
	task, found, err := readAgentTask(d.projectManifestDir(entry), entry.Project.ID, id)
	if err == nil && (!found || (folderID != "" && task.FolderID != folderID)) {
		err = errQuestionMissing
	}
	return task, err
}

func (d *Desktop) askTask(entry projects.Entry, folderID string, in agentapi.AskTask) (agentapi.TaskQuestion, error) {
	return d.askAtRevision(entry, folderID, in, 0)
}

func completionQuestionID(taskID, writer string, revision uint64) string {
	return manifest.ScopedID("completion-check", taskID, writer+"\x00"+strconv.FormatUint(revision, 10))
}

func (d *Desktop) askAtRevision(entry projects.Entry, folderID string, in agentapi.AskTask, expectedRevision uint64) (agentapi.TaskQuestion, error) {
	var out agentapi.TaskQuestion
	if in.Kind == "completion" {
		in.Question = "Has the entire assignment finished? Verify the result on the originating PC."
	}
	in.Question = strings.TrimSpace(in.Question)
	if !validTaskMessage(in.Question) || (in.RequestID != "" && !projects.ValidID(in.RequestID)) ||
		(in.Kind != "" && in.Kind != "status" && in.Kind != "agent" && in.Kind != "interactive" && in.Kind != "completion") {
		return out, errQuestionArguments
	}
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	task, err := d.scopedTask(entry, folderID, in.TaskID)
	if err != nil {
		return out, err
	}
	if expectedRevision != 0 && (task.Revision != expectedRevision || task.Status != "working") {
		return out, errTaskChanged
	}
	dir := d.projectManifestDir(entry)
	writer, err := manifest.WriterID(dir)
	if err != nil {
		return out, err
	}
	domain := "question"
	if in.Kind != "" {
		domain += "-" + in.Kind
	}
	id := manifest.ScopedID(domain, task.ID, writer+"\x00"+in.RequestID+"\x00"+in.Question)
	var targetRevision uint64
	if in.Kind == "completion" {
		targetRevision = task.Revision
		if task.Status == "completed" && targetRevision > 1 {
			targetRevision-- // A retry after completion refers to the last open revision.
		}
		id = completionQuestionID(task.ID, writer, targetRevision)
	}
	q, found, err := readQuestion(dir, id)
	if err != nil {
		return out, err
	}
	if found {
		if q.Writer != writer || q.TaskID != task.ID || q.Question != in.Question || q.Kind != in.Kind {
			return out, errors.New("question does not match its original request")
		}
		return questionWithAnswer(dir, q, task)
	}
	q = storedQuestion{Writer: writer, QuestionMessage: agentapi.QuestionMessage{
		ID: id, TaskID: task.ID, Question: in.Question, Device: d.activityDeviceName(), AskedAt: time.Now().UTC(), Kind: in.Kind, TaskRevision: targetRevision,
	}}
	if err = manifest.Write(filepath.Join(dir, "question-"+id+".json"), q); err != nil {
		return out, err
	}
	return questionWithAnswer(dir, q, task)
}

func (d *Desktop) answerTask(entry projects.Entry, folderID string, in agentapi.AnswerTask) (agentapi.TaskQuestion, error) {
	return d.recordAnswer(entry, folderID, in, answerOrigin{})
}

// A background reply is valid only for the state its agent inspected.
type answerOrigin struct {
	name           string
	revision       uint64
	previousReview *agentapi.TaskAnswer
}

func (d *Desktop) agentAnswerTaskQuestion(w http.ResponseWriter, r *http.Request) {
	release, err := d.registry().LockFolderChanges()
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "project_library_unavailable")
		return
	}
	defer release()
	questionEndpoint(d, d.answerTask)(w, r)
}

func (d *Desktop) recordAnswer(entry projects.Entry, folderID string, in agentapi.AnswerTask, origin answerOrigin) (agentapi.TaskQuestion, error) {
	var out agentapi.TaskQuestion
	in.Answer = strings.TrimSpace(in.Answer)
	if !projects.ValidID(in.QuestionID) || !validTaskMessage(in.Answer) {
		return out, errQuestionArguments
	}
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	dir := d.projectManifestDir(entry)
	q, found, err := readQuestion(dir, in.QuestionID)
	if err != nil {
		return out, err
	}
	if !found {
		return out, errQuestionMissing
	}
	task, err := d.scopedTask(entry, folderID, q.TaskID)
	if err != nil {
		return out, err
	}
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return out, err
	}
	if writer != task.Writer {
		return out, errQuestionOwner
	}
	if q.Kind == "completion" {
		if origin.name != "" && !sameCompletionAnswer(completionAnswer(task, in.TaskRevision), origin.previousReview) {
			return out, errTaskChanged
		}
		return d.recordCompletionReview(entry, q, task, in, origin.name)
	}
	if in.Outcome != "" || in.TaskRevision != 0 {
		return out, errCompletionAnswer
	}
	out, err = questionWithAnswer(dir, q, task)
	if err != nil {
		return out, err
	}
	if out.Answer != nil {
		if out.Answer.Text != in.Answer {
			return out, errAlreadyAnswered
		}
		return out, nil
	}
	if origin.revision != 0 && origin.revision != task.Revision {
		return out, errors.New("the task changed while answering the question")
	}
	out.Answer = &agentapi.TaskAnswer{Text: in.Answer, AnsweredAt: time.Now().UTC(), Source: origin.name, TaskRevision: task.Revision}
	return out, manifest.Write(filepath.Join(dir, "answer-"+q.ID+".json"), storedAnswer{
		QuestionID: q.ID, Writer: writer, TaskAnswer: *out.Answer,
	})
}

func (d *Desktop) listTaskQuestions(entry projects.Entry, folderID string, in agentapi.QuestionFilter) (agentapi.TaskQuestions, error) {
	result := agentapi.TaskQuestions{Questions: []agentapi.TaskQuestion{}}
	var tasks []AgentTask
	var err error
	if in.TaskID != "" {
		var task AgentTask
		task, err = d.scopedTask(entry, folderID, in.TaskID)
		tasks = []AgentTask{task}
	} else {
		tasks, err = d.readProjectTasks(entry, "", folderID)
	}
	if err != nil {
		return result, err
	}
	dir := d.projectManifestDir(entry)
	var writer string
	if in.Inbox || in.AskedHere {
		writer, err = manifest.LocalWriterID(dir)
		if err != nil || writer == "" {
			return result, err
		}
	}
	var askedBy string
	if in.AskedHere {
		askedBy = writer
	}
	questions, err := readTaskQuestions(dir, tasks, askedBy)
	for _, task := range tasks {
		for _, q := range questions[task.ID] {
			if !in.Inbox || (task.Writer == writer && needsOwnerAnswer(q, task)) {
				result.Questions = append(result.Questions, q)
			}
		}
	}
	return result, err
}

func needsOwnerAnswer(q agentapi.TaskQuestion, task AgentTask) bool {
	if q.Kind == "completion" {
		return task.Status == "working" && q.TaskRevision == task.Revision && (q.Answer == nil || q.Answer.Outcome == "unknown")
	}
	return q.Answer == nil
}

func questionEndpoint[In, Out any](d *Desktop, run func(projects.Entry, string, In) (Out, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entry, _, ok := d.taskRequestTarget(w, r)
		if !ok {
			return
		}
		var input In
		if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &input) {
			writeAgentError(w, http.StatusBadRequest, "invalid_question_body")
			return
		}
		out, err := run(entry, r.PathValue("folder"), input)
		if err == nil {
			writeAgentJSON(w, http.StatusOK, out)
			return
		}
		var status int
		switch err {
		case errQuestionArguments, errCompletionAnswer:
			status = http.StatusBadRequest
		case errQuestionMissing:
			status = http.StatusNotFound
		case errQuestionOwner:
			status = http.StatusForbidden
		case errAlreadyAnswered, errTaskChanged:
			status = http.StatusConflict
		default:
			writeAgentError(w, http.StatusInternalServerError, "task_store_unavailable")
			return
		}
		writeAgentJSON(w, status, map[string]string{"error": "task_question_rejected", "message": err.Error()})
	}
}
