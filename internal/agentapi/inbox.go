package agentapi

import (
	"cmp"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
)

type WorkNotice struct {
	WorkerID      string                  `json:"worker_id,omitempty" jsonschema:"Public ID of the worker assigned to a handoff."`
	Kind          string                  `json:"kind"`
	Role          string                  `json:"role,omitempty" jsonschema:"For a handoff, whether this PC is its worker or its requester. Empty if it is both."`
	ID            string                  `json:"id"`
	TaskID        string                  `json:"task_id,omitempty"`
	Status        string                  `json:"status,omitempty"`
	State         string                  `json:"state,omitempty"`
	Revision      uint64                  `json:"revision,omitempty"`
	ReplyRevision uint64                  `json:"reply_revision,omitempty"`
	Delivered     bool                    `json:"delivered,omitempty"`
	AppStep       *handoff.AppStepSummary `json:"app_step,omitempty"`
	Outcome       string                  `json:"outcome,omitempty"`
}

type WorkInbox struct {
	Notices       []WorkNotice `json:"notices"`
	ManualHandoff bool         `json:"manual_handoff,omitempty"`
	// ResourceHint tells an agent that this PC is short of CPU or memory while
	// another one might help.
	ResourceHint string `json:"resource_hint,omitempty"`
}

func (inbox *WorkInbox) AddHandoff(j handoff.Summary) {
	assigned := j.LocalWorker && j.Service == ""
	pending := assigned && j.Status != "completed" && j.Status != "declined"
	if pending {
		inbox.ManualHandoff = true
	}
	// Files that are still arriving need no agent. Changed ones never arrive.
	reported := j.LocalRequester && j.Revision > 0 && (j.State != "waiting" || j.InputsChanged)
	if !pending && !reported && !(assigned && j.State == "cancelled") {
		return
	}
	notice := WorkNotice{Kind: "handoff", ID: j.ID, WorkerID: j.WorkerID, Status: j.Status, State: j.State, Revision: j.Revision,
		ReplyRevision: j.ReplyRevision, Delivered: j.Delivery != nil, AppStep: j.AppStep}
	switch {
	case !j.LocalRequester:
		notice.Role = "worker"
	case !j.LocalWorker:
		notice.Role = "requester"
	}
	inbox.Notices = append(inbox.Notices, notice)
}

func (inbox *WorkInbox) AddQuestion(kind string, q TaskQuestion) {
	notice := WorkNotice{Kind: kind, ID: q.ID, TaskID: q.TaskID, Revision: q.TaskRevision}
	if q.Answer != nil {
		notice.Outcome, notice.Revision = q.Answer.Outcome, cmp.Or(q.TaskRevision, q.Answer.TaskRevision)
	}
	inbox.Notices = append(inbox.Notices, notice)
}

// ByOthers keeps what somebody else can change about a notice. A worker's own
// reports and a requester's own replies move the same record, and neither
// tells its author anything new.
func (n WorkNotice) ByOthers() WorkNotice {
	switch n.Role {
	case "worker":
		n.Status, n.Revision = "", 0
		if n.State != "cancelled" {
			n.State = ""
		}
	case "requester":
		n.ReplyRevision = 0
	}
	return n
}
