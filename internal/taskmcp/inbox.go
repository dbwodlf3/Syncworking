package taskmcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type waitInput struct {
	Cursor         string `json:"cursor,omitempty" jsonschema:"Cursor returned by the previous wait in this folder."`
	TimeoutSeconds *int   `json:"timeout_seconds,omitempty" jsonschema:"Wait up to 60 seconds. Default 45. Zero reads the current inbox immediately."`
}

type inboxView struct {
	Cursor  string                `json:"cursor"`
	Changed bool                  `json:"changed"`
	Notices []agentapi.WorkNotice `json:"notices" jsonschema:"New or changed notices since the given cursor. All current notices without a cursor or with one from another session."`
}

// seenInbox is what an agent already knows when it returns with a cursor.
type seenInbox struct {
	cursor  string
	notices []agentapi.WorkNotice
}

// Several agents can wait on one connection, each with its own last cursor.
const rememberedCursors = 32

func (c *connection) readInbox(ctx context.Context, filter string) (agentapi.WorkInbox, error) {
	inbox := agentapi.WorkInbox{Notices: []agentapi.WorkNotice{}}
	err := c.request(ctx, "GET", "/inbox", filter, "", nil, &inbox)
	return inbox, err
}

func (c *connection) inbox(ctx context.Context, since string) (inboxView, error) {
	folder, err := c.bind(ctx)
	if err != nil {
		return inboxView{}, err
	}
	inbox, err := c.readInbox(ctx, "")
	if err != nil {
		return inboxView{}, err
	}
	notices := inbox.Notices
	slices.SortFunc(notices, func(a, b agentapi.WorkNotice) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.ID, b.ID)
	})
	data, err := json.Marshal(notices)
	if err != nil {
		return inboxView{}, err
	}
	sum := sha256.Sum256(append([]byte(folder.path()+"\x00"), data...))
	view := inboxView{Cursor: hex.EncodeToString(sum[:])}
	view.Notices = c.unseen(since, view.Cursor, notices)
	view.Changed = len(view.Notices) > 0
	return view, nil
}

// unseen lists the notices that changed after the given cursor and remembers
// the current ones. The cursor of another session is known only while nothing
// has changed.
func (c *connection) unseen(since, cursor string, notices []agentapi.WorkNotice) []agentapi.WorkNotice {
	c.mu.Lock()
	defer c.mu.Unlock()
	known := []agentapi.WorkNotice{}
	if since == cursor {
		known = notices
	}
	if i := slices.IndexFunc(c.seen, func(s seenInbox) bool { return s.cursor == since }); i >= 0 {
		known = c.seen[i].notices
	}
	if !slices.ContainsFunc(c.seen, func(s seenInbox) bool { return s.cursor == cursor }) {
		c.seen = append(c.seen, seenInbox{cursor, notices})
		c.seen = c.seen[max(0, len(c.seen)-rememberedCursors):]
	}
	changed := []agentapi.WorkNotice{}
	for _, notice := range notices {
		if !slices.ContainsFunc(known, func(old agentapi.WorkNotice) bool {
			return reflect.DeepEqual(old.ByOthers(), notice.ByOthers())
		}) {
			changed = append(changed, notice)
		}
	}
	return changed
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
	for first := true; ; first = false {
		view, err := c.inbox(ctx, in.Cursor)
		remaining := time.Until(end)
		// A wait that has begun outlasts a restart of the app.
		if err != nil && (first || remaining <= 0 || errors.Is(err, errFolderInactive)) {
			return nil, inboxView{}, err
		}
		if err == nil && (view.Changed || remaining <= 0) {
			return nil, view, nil
		}
		select {
		case <-ctx.Done():
			return nil, inboxView{}, ctx.Err()
		case <-time.After(min(remaining, 2*time.Second)):
		}
	}
}
