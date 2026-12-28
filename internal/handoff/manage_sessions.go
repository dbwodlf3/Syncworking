package handoff

import (
	"context"
	"slices"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type SessionControl struct {
	TaskKey       string `json:"task_key" jsonschema:"Original private key of the lead's task."`
	Action        string `json:"action,omitempty" jsonschema:"status (default), reply, cancel, or cancel_all."`
	Ref           string `json:"ref,omitempty" jsonschema:"Stable part ref for a reply or a single cancellation."`
	ReplyRevision uint64 `json:"reply_revision,omitempty"`
	Note          string `json:"note,omitempty"`
}

func (s *Session) ManageSessions(ctx context.Context, root string, in SessionControl) (List, error) {
	if !projects.ValidID(in.TaskKey) || root != manifest.ScopedID("task", s.folderID, in.TaskKey) ||
		!slices.Contains([]string{"", "status", "cancel", "cancel_all", "reply"}, in.Action) ||
		((in.Action == "cancel" || in.Action == "reply") && !tagPattern.MatchString(in.Ref)) {
		return List{}, invalid("use the original task key and a valid action and part reference")
	}
	list, err := s.List(ctx, Filter{})
	if err != nil {
		return List{}, err
	}
	list.Handoffs = slices.DeleteFunc(list.Handoffs, func(j Summary) bool { return j.Session == nil || j.Session.RootID != root })
	if in.Action == "" || in.Action == "status" {
		return list, nil
	}
	found := false
	for _, j := range list.Handoffs {
		if !j.LocalRequester || j.Session.Depth != 1 || (in.Action != "cancel_all" && j.Session.Ref != in.Ref) {
			continue
		}
		key := s.sessionKey(in.TaskKey, j.Session.Ref)
		if s.sessionID(key) != j.ID {
			continue
		}
		found = true
		if in.Action == "reply" {
			if j.Status != "issue" || j.Replied {
				return List{}, conflict("check the latest question before answering")
			}
			_, err = s.Reply(ctx, Reply{RequestKey: key, Revision: in.ReplyRevision, Note: in.Note})
		} else if !terminalReport(j.Status) {
			_, err = s.Cancel(ctx, CancelRequest{RequestKey: key})
		}
		if err != nil {
			return List{}, err
		}
	}
	if !found && in.Action != "cancel_all" {
		return List{}, invalid("unknown direct child of this task")
	}
	return s.ManageSessions(ctx, root, SessionControl{TaskKey: in.TaskKey})
}
