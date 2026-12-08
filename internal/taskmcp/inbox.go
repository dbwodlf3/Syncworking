package taskmcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type waitInput struct {
	Cursor         string `json:"cursor,omitempty" jsonschema:"Cursor returned by the previous wait in this folder."`
	TimeoutSeconds *int   `json:"timeout_seconds,omitempty" jsonschema:"Wait up to 60 seconds. Default 45. Zero reads the current inbox immediately."`
}

type workNotice struct {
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

type inboxView struct {
	Cursor  string       `json:"cursor"`
	Changed bool         `json:"changed"`
	Notices []workNotice `json:"notices"`
}

func (c *connection) inbox(ctx context.Context) (inboxView, error) {
	view := inboxView{Notices: []workNotice{}}
	var jobs handoff.List
	if err := c.request(ctx, "POST", c.folderPath+"/handoffs/list_handoffs", "", "", handoff.Filter{LocalOnly: true}, &jobs); err != nil {
		return view, err
	}
	for _, j := range jobs.Handoffs {
		if (j.LocalWorker && j.Service == "" && j.Status != "completed" && j.Status != "declined") || (j.LocalRequester && j.Revision > 0) {
			view.Notices = append(view.Notices, workNotice{Kind: "handoff", ID: j.ID, Status: j.Status, Revision: j.Revision, ReplyRevision: j.ReplyRevision, Delivered: j.Delivery != nil, AppStep: j.AppStep})
		}
	}
	for _, filter := range []agentapi.QuestionFilter{{Inbox: true}, {AskedHere: true}} {
		var qs agentapi.TaskQuestions
		if err := c.request(ctx, "POST", c.folderPath+"/task-questions/list_task_questions", "", "", filter, &qs); err != nil {
			return view, err
		}
		for _, q := range qs.Questions {
			kind := "question"
			if filter.AskedHere {
				if q.Answer == nil {
					continue
				}
				kind = "answer"
			}
			notice := workNotice{Kind: kind, ID: q.ID, TaskID: q.TaskID, Revision: q.TaskRevision}
			if q.Answer != nil {
				notice.Outcome = q.Answer.Outcome
			}
			view.Notices = append(view.Notices, notice)
		}
	}
	slices.SortFunc(view.Notices, func(a, b workNotice) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.ID, b.ID)
	})
	data, err := json.Marshal(view.Notices)
	if err != nil {
		return view, err
	}
	sum := sha256.Sum256(append([]byte(c.folderPath+"\x00"), data...))
	view.Cursor = hex.EncodeToString(sum[:])
	return view, nil
}

// The requesting agent holds one cancellable MCP call. Each short local API
// read revalidates the folder, including after a move or re-registration.
func (c *connection) waitForWork(ctx context.Context, _ *mcp.CallToolRequest, in waitInput) (*mcp.CallToolResult, inboxView, error) {
	seconds := 45
	if in.TimeoutSeconds != nil {
		seconds = *in.TimeoutSeconds
	}
	if seconds < 0 || seconds > 60 {
		return nil, inboxView{}, errors.New("timeout_seconds must be between 0 and 60")
	}
	if in.Cursor != "" {
		if raw, err := hex.DecodeString(in.Cursor); err != nil || len(raw) != sha256.Size {
			return nil, inboxView{}, errors.New("use the cursor returned by wait_for_work")
		}
	}
	end := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		view, err := c.inbox(ctx)
		if err != nil {
			return nil, inboxView{}, err
		}
		view.Changed = (in.Cursor != "" && view.Cursor != in.Cursor) || (in.Cursor == "" && len(view.Notices) > 0)
		if view.Changed {
			return nil, view, nil
		}
		remaining := time.Until(end)
		if remaining <= 0 {
			view.Notices = []workNotice{}
			return nil, view, nil
		}
		select {
		case <-ctx.Done():
			return nil, inboxView{}, ctx.Err()
		case <-time.After(min(remaining, 2*time.Second)):
		}
	}
}
