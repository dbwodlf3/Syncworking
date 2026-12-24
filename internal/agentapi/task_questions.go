package agentapi

import "time"

type AskTask struct {
	TaskID    string `json:"task_id" jsonschema:"Public ID from list_tasks in this folder."`
	Question  string `json:"question,omitempty" jsonschema:"Question for the PC that registered this task, up to 2048 UTF-8 bytes. Omit it for kind=completion and kind=status."`
	RequestID string `json:"request_id,omitempty" jsonschema:"Optional new 32-character lowercase hex ID to ask the same question again. Keep it unchanged for retries. A status question needs none once the task has changed."`
	Kind      string `json:"kind,omitempty" jsonschema:"Use completion to ask the originating PC to verify and close finished work, status for its last report, interactive for its interactive agent, or agent for a reply from its records. Without a kind, either agent may answer."`
}

type QuestionFilter struct {
	TaskID    string `json:"task_id,omitempty" jsonschema:"Only questions about this task."`
	Inbox     bool   `json:"inbox,omitempty" jsonschema:"Only unanswered questions addressed to this PC."`
	AskedHere bool   `json:"asked_here,omitempty" jsonschema:"Questions asked by this installation, including answers."`
	ListPage
}

type AnswerTask struct {
	QuestionID   string `json:"question_id" jsonschema:"Question ID from this PC's inbox."`
	Answer       string `json:"answer" jsonschema:"Answer from the originating PC, up to 2048 UTF-8 bytes."`
	Outcome      string `json:"outcome,omitempty" jsonschema:"For a completion question only, choose completed, working, or unknown after checking the actual result. Give the evidence in answer."`
	TaskRevision uint64 `json:"task_revision,omitempty" jsonschema:"For a completion question, copy its exact task_revision. Newer work requires a new check."`
}

type QuestionMessage struct {
	ID           string    `json:"id"`
	TaskID       string    `json:"task_id"`
	Question     string    `json:"question"`
	Device       string    `json:"device"`
	AskedAt      time.Time `json:"asked_at"`
	Kind         string    `json:"kind,omitempty"`
	Code         string    `json:"code,omitempty" jsonschema:"last_report marks the standard question of kind=status."`
	TaskRevision uint64    `json:"task_revision,omitempty"`
	Automatic    bool      `json:"automatic,omitempty" jsonschema:"Syncworking asked this by itself after a quiet period."`
}

type TaskAnswer struct {
	Text         string    `json:"text"`
	AnsweredAt   time.Time `json:"answered_at"`
	Source       string    `json:"source,omitempty"`
	TaskRevision uint64    `json:"task_revision,omitempty"`
	Outcome      string    `json:"outcome,omitempty" jsonschema:"Verdict on a completion check: completed, working or unknown from the originating PC, superseded by a newer report, or closed by the project manager without a confirmed result."`
	// Code names a text that Syncworking wrote itself, so that the window can
	// show it in the person's language: last_report, report_awaited and
	// report_unconfirmed describe Report, completion_unverified and
	// completion_closed stand alone.
	Code   string       `json:"code,omitempty"`
	Report StatusReport `json:"report,omitzero"`
}

// StatusReport is the last report that an automatic status answer is based on.
type StatusReport struct {
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
	Note      string    `json:"note,omitempty"`
}

type TaskQuestion struct {
	QuestionMessage
	Answer *TaskAnswer `json:"answer,omitempty"`
}

type TaskQuestions struct {
	Questions []TaskQuestion `json:"questions"`
	ListRange
}

type CompleteLocalTask struct {
	TaskID   string `json:"task_id" jsonschema:"Public ID of a task originating on this PC."`
	Revision uint64 `json:"revision" jsonschema:"Latest observed revision of the report."`
	Note     string `json:"note" jsonschema:"Verified result of the finished assignment, up to 2048 UTF-8 bytes."`
}
