package desktop

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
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
	// An agent asked for this completion check. Versions up to v1.0.13 do not tell,
	// and they write most of these checks by themselves.
	ByAgent bool `json:"by_agent,omitempty"`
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
	errListRange         = errors.New("use a limit from 1 to 500 and an offset of 0 or more")
)

func validTaskMessage(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 2048
}

func readQuestion(dir, id string) (storedQuestion, bool, error) {
	q, found, err := manifest.ReadIntact[storedQuestion](filepath.Join(dir, "question-"+id+".json"))
	q.Automatic = q.Kind == "completion" && !q.ByAgent
	return q, found && q.ID == id && projects.ValidID(q.TaskID) && projects.ValidChangeID(q.Writer) &&
		!q.AskedAt.IsZero() && validTaskMessage(q.Question), err
}

func readAnswer(dir, id string) (storedAnswer, bool, error) {
	a, found, err := manifest.ReadIntact[storedAnswer](filepath.Join(dir, "answer-"+id+".json"))
	return a, found && a.QuestionID == id && !a.AnsweredAt.IsZero() && validTaskMessage(a.Text), err
}

// withAnswer joins a question with its answer. The task holds the verdict on
// its completion. Only its own PC can answer the other questions.
func (q storedQuestion) withAnswer(task AgentTask, a storedAnswer) (agentapi.TaskQuestion, error) {
	view := agentapi.TaskQuestion{QuestionMessage: q.QuestionMessage}
	if q.Kind != "completion" {
		if a.QuestionID == q.ID && a.Writer == task.Writer {
			view.Answer = &a.TaskAnswer
		}
		return view, nil
	}
	if q.TaskRevision == 0 || q.ID != completionQuestionID(task.ID, q.Writer, q.TaskRevision) {
		return view, errQuestionArguments
	}
	view.Answer = completionAnswer(task, q.TaskRevision)
	return view, nil
}

func questionWithAnswer(dir string, q storedQuestion, task AgentTask) (agentapi.TaskQuestion, error) {
	answer, found, err := readAnswer(dir, q.ID)
	if err != nil {
		return agentapi.TaskQuestion{QuestionMessage: q.QuestionMessage}, err
	}
	if !found {
		answer = storedAnswer{}
	}
	return q.withAnswer(task, answer)
}

type askedQuestion struct {
	agentapi.TaskQuestion
	writer string
	task   AgentTask
}

// taskQuestions returns the questions about these tasks, oldest first.
func (w workListing) taskQuestions(tasks []AgentTask) ([]askedQuestion, error) {
	if len(tasks) == 0 {
		return nil, nil
	}
	questions, err := w.desktop.questionRecords.From(w.files, "question-", func(id string) (storedQuestion, bool, error) {
		return readQuestion(w.dir, id)
	})
	if err != nil {
		return nil, err
	}
	if len(questions) == 0 {
		return nil, nil
	}
	records, err := w.desktop.answerRecords.From(w.files, "answer-", func(id string) (storedAnswer, bool, error) {
		return readAnswer(w.dir, id)
	})
	if err != nil {
		return nil, err
	}
	answers := make(map[string]storedAnswer, len(records))
	for _, a := range records {
		answers[a.QuestionID] = a
	}
	byID := make(map[string]AgentTask, len(tasks))
	for _, task := range tasks {
		byID[task.ID] = task
	}
	var asked []askedQuestion
	for _, q := range questions {
		if task, ok := byID[q.TaskID]; ok {
			if view, err := q.withAnswer(task, answers[q.ID]); err == nil {
				asked = append(asked, askedQuestion{view, q.Writer, task})
			}
		}
	}
	slices.SortStableFunc(asked, func(a, b askedQuestion) int { return a.AskedAt.Compare(b.AskedAt) })
	return asked, nil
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
	var code string
	in.Question = strings.TrimSpace(in.Question)
	switch {
	case in.Kind == "completion":
		in.Question = "Has the entire assignment finished? Verify the result on the originating PC."
	case in.Kind == "status" && in.Question == "":
		in.Question, code = "What is the last report on this task?", "last_report"
	}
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
	automatic := expectedRevision != 0
	if automatic && (task.Revision != expectedRevision || task.Status != "working") {
		return out, errTaskChanged
	}
	dir := d.projectManifestDir(entry)
	writer, err := manifest.WriterID(dir)
	if err != nil {
		return out, err
	}
	domain, request := "question", in.RequestID+"\x00"+in.Question
	if in.Kind != "" {
		domain += "-" + in.Kind
	}
	if in.Kind == "status" {
		// The same words ask again once there is something new to report.
		known, _ := task.lastReport(time.Now())
		request += "\x00" + known
	}
	id := manifest.ScopedID(domain, task.ID, writer+"\x00"+request)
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
	if found && (q.Writer != writer || q.TaskID != task.ID || q.Question != in.Question || q.Kind != in.Kind) {
		return out, errors.New("question does not match its original request")
	}
	if !found {
		q = storedQuestion{Writer: writer, QuestionMessage: agentapi.QuestionMessage{
			ID: id, TaskID: task.ID, Question: in.Question, Device: d.activityDeviceName(), AskedAt: time.Now().UTC(), Kind: in.Kind, Code: code, TaskRevision: targetRevision, Automatic: automatic,
		}}
	}
	if !found || (q.Automatic && !automatic) {
		q.Automatic = automatic // An agent now waits for this answer, too.
		q.ByAgent = in.Kind == "completion" && !automatic
		if err = manifest.Write(filepath.Join(dir, "question-"+id+".json"), q); err != nil {
			return out, err
		}
	}
	closure, found, err := readTaskClosure(dir, task.ID)
	if err != nil {
		return out, err
	}
	if found {
		task = closure.apply(task, time.Now())
	}
	return questionWithAnswer(dir, q, task)
}

func (d *Desktop) answerTask(entry projects.Entry, folderID string, in agentapi.AnswerTask) (agentapi.TaskQuestion, error) {
	return d.recordAnswer(entry, folderID, in, answerOrigin{observed: d.observedFiles(entry, in)})
}

// A background reply has a name and is valid only for the state its agent
// inspected. An interactive one carries the file versions it covers.
type answerOrigin struct {
	name           string
	revision       uint64
	previousReview *agentapi.TaskAnswer
	observed       map[string]string
	code           string
	report         agentapi.StatusReport
}

func (d *Desktop) agentAnswerTaskQuestion(w http.ResponseWriter, r *http.Request) {
	// Receive the body first. All processes wait for the folder lock.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, manifest.MaxRecordBytes))
	if err != nil {
		writeAgentError(w, http.StatusBadRequest, "invalid_question_body")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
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
		return d.recordCompletionReview(entry, q, task, in, origin)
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
	out.Answer = &agentapi.TaskAnswer{Text: in.Answer, AnsweredAt: time.Now().UTC(), Source: origin.name, TaskRevision: task.Revision, Code: origin.code, Report: origin.report}
	return out, manifest.Write(filepath.Join(dir, "answer-"+q.ID+".json"), storedAnswer{
		QuestionID: q.ID, Writer: writer, TaskAnswer: *out.Answer,
	})
}

// listTaskQuestions returns every match, open questions first and then the
// newest. The receiver works through all of them.
func (d *Desktop) listTaskQuestions(entry projects.Entry, folderID string, in agentapi.QuestionFilter) (agentapi.TaskQuestions, error) {
	result := agentapi.TaskQuestions{Questions: []agentapi.TaskQuestion{}}
	if in.TaskID != "" {
		if _, err := d.scopedTask(entry, folderID, in.TaskID); err != nil {
			return result, err
		}
	}
	work, err := d.listWork(entry)
	if err != nil {
		return result, err
	}
	tasks, err := work.tasks("", folderID)
	if err != nil {
		return result, err
	}
	dir := d.projectManifestDir(entry)
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return result, err
	}
	questions, err := work.taskQuestions(tasks)
	for _, q := range slices.Backward(questions) {
		if (in.TaskID == "" || q.TaskID == in.TaskID) && (!in.AskedHere || q.writer == writer) &&
			(!in.Inbox || (q.task.Writer == writer && needsOwnerAnswer(q.TaskQuestion, q.task))) {
			result.Questions = append(result.Questions, q.TaskQuestion)
		}
	}
	slices.SortStableFunc(result.Questions, func(a, b agentapi.TaskQuestion) int { return openFirst(a.Answer != nil, b.Answer != nil) })
	return result, err
}

func (d *Desktop) pageTaskQuestions(entry projects.Entry, folderID string, in agentapi.QuestionFilter) (agentapi.TaskQuestions, error) {
	result, err := d.listTaskQuestions(entry, folderID, in)
	if err != nil {
		return result, err
	}
	var ok bool
	if result.Questions, result.ListRange, ok = agentapi.Page(result.Questions, in.ListPage); !ok {
		return result, errListRange
	}
	return result, nil
}

// An agent can add to a background review that found too little evidence. Once
// an agent itself could not tell, only a new turn or report asks again.
func needsOwnerAnswer(q agentapi.TaskQuestion, task AgentTask) bool {
	if q.Kind == "completion" && (task.Status != "working" || task.placeholder() || q.TaskRevision != task.Revision) {
		return false
	}
	return q.Answer == nil || (q.Answer.Outcome == "unknown" && q.Answer.Source != "interactive")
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
		case errQuestionArguments, errCompletionAnswer, errListRange:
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
		writeAgentRefusal(w, status, "task_question_rejected", agentMessage(err))
	}
}
