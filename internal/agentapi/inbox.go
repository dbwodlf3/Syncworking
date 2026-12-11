package agentapi

import "github.com/dbwodlf3/Syncworking/internal/handoff"

type WorkNotice struct {
	Kind          string                  `json:"kind"`
	ID            string                  `json:"id"`
	TaskID        string                  `json:"task_id,omitempty"`
	Status        string                  `json:"status,omitempty"`
	Revision      uint64                  `json:"revision,omitempty"`
	ReplyRevision uint64                  `json:"reply_revision,omitempty"`
	Delivered     bool                    `json:"delivered,omitempty"`
	AppStep       *handoff.AppStepSummary `json:"app_step,omitempty"`
	Outcome       string                  `json:"outcome,omitempty"`
}

type WorkInbox struct {
	Notices       []WorkNotice `json:"notices"`
	ManualHandoff bool         `json:"manual_handoff,omitempty"`
}

func (inbox *WorkInbox) AddHandoff(j handoff.Summary) {
	pending := j.LocalWorker && j.Service == "" && j.Status != "completed" && j.Status != "declined"
	if pending {
		inbox.ManualHandoff = true
	}
	if pending || (j.LocalRequester && j.Revision > 0) {
		inbox.Notices = append(inbox.Notices, WorkNotice{Kind: "handoff", ID: j.ID, Status: j.Status, Revision: j.Revision,
			ReplyRevision: j.ReplyRevision, Delivered: j.Delivery != nil, AppStep: j.AppStep})
	}
}

func (inbox *WorkInbox) AddQuestion(kind string, q TaskQuestion) {
	notice := WorkNotice{Kind: kind, ID: q.ID, TaskID: q.TaskID, Revision: q.TaskRevision}
	if q.Answer != nil {
		notice.Outcome = q.Answer.Outcome
	}
	inbox.Notices = append(inbox.Notices, notice)
}
