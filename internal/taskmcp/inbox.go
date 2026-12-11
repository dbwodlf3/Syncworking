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

type inboxView struct {
	Cursor  string                `json:"cursor"`
	Changed bool                  `json:"changed"`
	Notices []agentapi.WorkNotice `json:"notices"`
}

// Older local APIs expose the same records through the individual list routes.
func (c *connection) readInbox(ctx context.Context) (agentapi.WorkInbox, error) {
	inbox := agentapi.WorkInbox{Notices: []agentapi.WorkNotice{}}
	if c.folderInbox {
		err := c.request(ctx, "GET", c.folderPath+"/inbox", "", "", nil, &inbox)
		return inbox, err
	}
	var jobs handoff.List
	if err := c.request(ctx, "POST", c.folderPath+"/handoffs/list_handoffs", "", "", handoff.Filter{LocalOnly: true}, &jobs); err != nil {
		return inbox, err
	}
	for _, j := range jobs.Handoffs {
		inbox.AddHandoff(j)
	}
	for _, filter := range []agentapi.QuestionFilter{{Inbox: true}, {AskedHere: true}} {
		var qs agentapi.TaskQuestions
		if err := c.request(ctx, "POST", c.folderPath+"/task-questions/list_task_questions", "", "", filter, &qs); err != nil {
			return inbox, err
		}
		for _, q := range qs.Questions {
			if filter.Inbox {
				inbox.AddQuestion("question", q)
			} else if q.Answer != nil {
				inbox.AddQuestion("answer", q)
			}
		}
	}
	return inbox, nil
}

func (c *connection) inbox(ctx context.Context) (inboxView, error) {
	inbox, err := c.readInbox(ctx)
	if err != nil {
		return inboxView{}, err
	}
	view := inboxView{Notices: inbox.Notices}
	slices.SortFunc(view.Notices, func(a, b agentapi.WorkNotice) int {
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
			view.Notices = []agentapi.WorkNotice{}
			return nil, view, nil
		}
		select {
		case <-ctx.Done():
			return nil, inboxView{}, ctx.Err()
		case <-time.After(min(remaining, 2*time.Second)):
		}
	}
}
