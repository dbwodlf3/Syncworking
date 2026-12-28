package taskmcp

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// Decode only lifecycle metadata. Prompts, transcripts, patches and final
// messages are never used as shared titles or reports. The hook looks at a
// command and a file name to see whether they concern the shared files.
type hookEvent struct {
	Name      string          `json:"hook_event_name"`
	Session   string          `json:"session_id"`
	Turn      string          `json:"turn_id"`
	AgentID   string          `json:"agent_id"`
	CWD       string          `json:"cwd"`
	Tool      string          `json:"tool_name"`
	Input     json.RawMessage `json:"tool_input"`
	Continued bool            `json:"stop_hook_active"`
}

// A subagent works on the assignment of its main agent, which begins and ends
// the turn and reports for both.
func (e hookEvent) applies() bool {
	switch e.Name {
	case "UserPromptSubmit", "Stop":
		return e.AgentID == "" && !e.Continued
	case "PreToolUse":
		return slices.Contains(agentapi.EditTools, e.Tool) && !e.onlyReads()
	case "PostToolUse":
		return slices.Contains(agentapi.ReportTools, e.Tool)
	}
	return false
}

func (e hookEvent) onlyReads() bool {
	if e.Tool != "Bash" && e.Tool != "PowerShell" && e.Tool != "exec_command" {
		return false
	}
	var in struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
	}
	if json.Unmarshal(e.Input, &in) != nil {
		return false
	}
	if e.Tool == "exec_command" && in.Cmd != "" {
		return in.Command == "" && onlyReads(in.Cmd)
	}
	return onlyReads(in.Command)
}

// editsElsewhere recognizes an edit tool that writes outside the shared folder,
// such as to the agent's own plan or memory.
func (c *connection) editsElsewhere(ctx context.Context, e hookEvent, folder *folderBinding) bool {
	var in struct {
		File     string `json:"file_path"`
		Notebook string `json:"notebook_path"`
	}
	if json.Unmarshal(e.Input, &in) != nil {
		return false
	}
	file := cmp.Or(in.File, in.Notebook)
	if !filepath.IsAbs(file) {
		return false
	}
	if relative, err := filepath.Rel(e.CWD, file); err == nil && filepath.IsLocal(relative) {
		return false
	}
	// Nobody has allowed this edit yet, so it must not lead to another server.
	if !realpath.OnDrive(file) && !strings.EqualFold(filepath.VolumeName(file), filepath.VolumeName(e.CWD)) {
		return true
	}
	directory := filepath.Dir(file)
	for {
		if _, err := os.Stat(directory); err == nil {
			break
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return false
		}
		directory = parent
	}
	target := &connection{api: c.api, workspace: directory, expectedFolder: folder.FolderID}
	_, err := target.lookup(ctx, "")
	return errors.Is(err, errFolderInactive)
}

// hookTurn keeps the private receipts of one prompt and of its whole session.
type hookTurn struct {
	key        string
	directory  string
	sessionDir string
}

func (c *connection) hookTurn(e hookEvent, folder *folderBinding) (hookTurn, error) {
	dir := filepath.Join(c.api.state, "task-hooks")
	slot := manifest.ScopedID("hook-"+c.clientName, folder.path(), e.Session+"\x00")
	var key string
	if e.Turn != "" {
		// A subagent of Codex has turns of its own. It works for the turn that
		// the last prompt has begun.
		file := filepath.Join(dir, slot+".json")
		if e.Name == "UserPromptSubmit" {
			if err := os.MkdirAll(dir, 0700); err != nil {
				return hookTurn{}, err
			}
			if err := atomicfile.WriteJSON(file, e.Turn); err != nil {
				return hookTurn{}, err
			}
		} else if e.AgentID != "" {
			if _, err := manifest.Read(file, &e.Turn); err != nil {
				return hookTurn{}, err
			}
		}
		slot = manifest.ScopedID("hook-"+c.clientName, folder.path(), e.Session+"\x00"+e.Turn)
		token, err := c.api.token()
		if err != nil {
			return hookTurn{}, err
		}
		mac := hmac.New(sha256.New, []byte(token))
		mac.Write([]byte("Syncworking task hook " + slot))
		key = hex.EncodeToString(mac.Sum(nil)[:16])
	} else {
		// Claude Code has a session ID but no turn ID. A new prompt gets a new
		// key and later events resume it. The prompt has left none if the app
		// was closed at that time.
		file := filepath.Join(dir, slot+".json")
		if e.Name != "UserPromptSubmit" {
			if _, err := manifest.Read(file, &key); err != nil {
				return hookTurn{}, err
			}
		}
		if !projects.ValidID(key) {
			var random [16]byte
			rand.Read(random[:])
			key = hex.EncodeToString(random[:])
			if err := os.MkdirAll(dir, 0700); err != nil {
				return hookTurn{}, err
			}
			if err := atomicfile.WriteJSON(file, key); err != nil {
				return hookTurn{}, err
			}
		}
	}
	return hookTurn{key: key, directory: filepath.Join(dir, manifest.ScopedID("hook-tasks", slot, key)),
		sessionDir: filepath.Join(dir, manifest.ScopedID("session-"+c.clientName, folder.path(), e.Session))}, nil
}

// Agents can resume an earlier assignment or start several in one turn.
// Separate private receipts keep simultaneous reports from replacing each other.
func (turn hookTurn) remember(key string) error {
	if err := writeKeyReceipt(turn.sessionDir, key); err != nil {
		return err
	}
	if key == turn.key {
		return nil
	}
	return writeKeyReceipt(turn.directory, key)
}

func keyReceipt(dir, key string) string {
	return "task-" + manifest.ScopedID("hook-receipt", filepath.Base(dir), key) + ".json"
}

func writeKeyReceipt(dir, key string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return atomicfile.WriteJSON(filepath.Join(dir, keyReceipt(dir, key)), key)
}

func (turn hookTurn) keys() ([]string, error) {
	return readKeyReceipts(turn.directory, turn.key, []string{turn.key})
}

func readKeyReceipts(dir, legacyScope string, keys []string) ([]string, error) {
	ids, err := manifest.RecordIDs(dir, "task-")
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		var key string
		found, err := manifest.Read(filepath.Join(dir, "task-"+id+".json"), &key)
		if err != nil {
			return nil, err
		}
		if found && projects.ValidID(key) && (id == manifest.ScopedID("hook-receipt", filepath.Base(dir), key) ||
			(legacyScope != "" && id == manifest.ScopedID("hook-receipt", legacyScope, key))) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// reportFile holds the revision that the agent itself reported in this turn.
func (turn hookTurn) reportFile(key string) string {
	return filepath.Join(turn.directory, "reported-"+manifest.ScopedID("hook-receipt", filepath.Base(turn.directory), key)+".json")
}

func (turn hookTurn) rememberReport(key string, revision uint64) error {
	if err := os.MkdirAll(turn.directory, 0700); err != nil {
		return err
	}
	return atomicfile.WriteJSON(turn.reportFile(key), revision)
}

func (turn hookTurn) hasReported(key string, task report) (bool, error) {
	var revision uint64
	found, err := manifest.Read(turn.reportFile(key), &revision)
	return found && revision == task.Revision && !task.Provisional, err
}

// openTasks returns this session's unfinished assignments, latest report first.
// Receipts of finished ones have served their purpose.
func (c *connection) openTasks(ctx context.Context, turn hookTurn) ([]string, map[string]report, error) {
	keys, err := readKeyReceipts(turn.sessionDir, "", nil)
	if err != nil {
		return nil, nil, err
	}
	open := make(map[string]report)
	for _, key := range keys {
		task, err := c.taskByKey(ctx, key)
		switch {
		case errors.Is(err, errTaskNotFound):
		case err != nil:
			return nil, nil, err
		case task.Status == "working":
			open[key] = task
		default:
			if err := os.Remove(filepath.Join(turn.sessionDir, keyReceipt(turn.sessionDir, key))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, nil, err
			}
		}
	}
	keys = slices.DeleteFunc(keys, func(key string) bool { return open[key].ID == "" })
	slices.SortFunc(keys, func(a, b string) int { return strings.Compare(open[b].UpdatedAt, open[a].UpdatedAt) })
	return keys, open, nil
}

func (c *connection) taskHook(ctx context.Context, input io.Reader, output io.Writer) error {
	var e hookEvent
	if err := json.NewDecoder(input).Decode(&e); err != nil {
		return errors.New("invalid task hook event")
	}
	var reply any = struct{}{}
	if e.applies() {
		if e.Session == "" || !filepath.IsAbs(e.CWD) {
			return errors.New("the task hook requires the session ID and its absolute working directory")
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		c.workspace = e.CWD
		answer, err := c.answerHook(ctx, e)
		switch {
		case err == nil:
			reply = answer
		case c.expectedFolder != "" && errors.Is(err, errFolderInactive):
		case errors.Is(err, errNotRunning) || errors.Is(err, context.DeadlineExceeded):
			// The person's work goes on without reports while the app is closed.
			if e.Name == "UserPromptSubmit" {
				reply = e.addContext("Syncworking is not running on this PC, so task reports for this shared folder are paused. Continue the user's work and report it when Syncworking runs again.")
			}
		default:
			return err
		}
	}
	return json.NewEncoder(output).Encode(reply)
}

func (e hookEvent) addContext(message string) any {
	return map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": e.Name, "additionalContext": message}}
}

// answerHook returns the hook's reply to the client. An empty object lets it continue.
func (c *connection) answerHook(ctx context.Context, e hookEvent) (any, error) {
	folder, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	turn, err := c.hookTurn(e, folder)
	if err != nil {
		return nil, err
	}
	switch e.Name {
	case "UserPromptSubmit":
		return c.beginTurn(ctx, e, turn)
	case "PreToolUse":
		return c.beforeEdit(ctx, e, folder, turn)
	case "PostToolUse":
		return struct{}{}, c.afterReport(ctx, e, turn)
	default:
		return c.endTurn(ctx, e, turn)
	}
}

func (c *connection) beginTurn(ctx context.Context, e hookEvent, turn hookTurn) (any, error) {
	message := fmt.Sprintf("This folder uses Syncworking. For a new shared assignment call start_task with private task_key %s, a public title and relative paths. Inspect its returned overlaps before editing. Resume continuing work with its original key. Use update_task for a checkpoint and complete_task for verified results. Review any file_conflicts pairs with compare_workspace_conflict before editing those files.", turn.key)
	inbox, err := c.readInbox(ctx, "resources=true")
	if err != nil {
		if errors.Is(err, errFolderInactive) || errors.Is(err, errNotRunning) || ctx.Err() != nil {
			return nil, err
		}
		message += " The local inbox could not be read. Retry wait_for_work with timeout_seconds=0 to check pending work."
	} else {
		questions := 0
		for _, notice := range inbox.Notices {
			if notice.Kind == "question" {
				questions++
			}
		}
		if questions > 0 {
			message += fmt.Sprintf(" This PC has %d task question(s) to review. Read list_task_questions with inbox=true. For completion questions check the assignment and reply with its task_revision, outcome and evidence.", questions)
		}
		if folder, err := c.bind(ctx); err == nil && folder.PeerRun && c.hasPeerTools(folder) && inbox.ResourceHint != "" {
			message += " " + inbox.ResourceHint
		}
		if inbox.ManualHandoff {
			message += " Another PC has sent an AI agent on this PC a request that is still open. Call list_handoffs with local_only=true and get_handoff for its latest report and reply."
		}
	}
	keys, open, err := c.openTasks(ctx, turn)
	if err != nil {
		return nil, err
	}
	// Agents tend to use the first key that they read.
	var current string
	for _, key := range keys {
		current += fmt.Sprintf("This session has the open Syncworking task %s at revision %d. To continue it use its private task_key %s. list_tasks has its checkpoint. ", open[key].ID, open[key].Revision, key)
	}
	return e.addContext(current + message), nil
}

// beforeEdit makes sure that work on shared files appears in the task list. A
// follow-up prompt usually continues the session's open assignment.
func (c *connection) beforeEdit(ctx context.Context, e hookEvent, folder *folderBinding, turn hookTurn) (any, error) {
	keys, err := turn.keys()
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if _, err := c.taskByKey(ctx, key); err == nil {
			return struct{}{}, nil
		} else if !errors.Is(err, errTaskNotFound) {
			return nil, err
		}
	}
	if c.editsElsewhere(ctx, e, folder) {
		return struct{}{}, nil
	}
	keys, _, err = c.openTasks(ctx, turn)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		return struct{}{}, turn.remember(keys[0])
	}
	label := "Codex"
	if c.clientName == "claude" {
		label = "Claude Code"
	}
	task, err := c.registerTask(ctx, startInput{TaskKey: turn.key, Agent: label, Title: "Work in shared folder"}, true)
	if err != nil {
		return nil, err
	}
	if err := turn.remember(turn.key); err != nil {
		return nil, err
	}
	if e.AgentID != "" {
		return struct{}{}, nil // The main agent is asked when its turn ends.
	}
	return e.addContext(fmt.Sprintf("Syncworking registered this assignment. Give it a descriptive title and paths with start_task using the same private task_key %s. Its current revision is %d.", turn.key, task.Revision)), nil
}

// afterReport follows an assignment that uses its own private key, once the
// corresponding report exists.
func (c *connection) afterReport(ctx context.Context, e hookEvent, turn hookTurn) error {
	var in struct {
		Key string `json:"task_key"`
	}
	if json.Unmarshal(e.Input, &in) != nil {
		return nil
	}
	in.Key = normalizedKey(in.Key)
	if !projects.ValidID(in.Key) {
		return nil
	}
	task, err := c.taskByKey(ctx, in.Key)
	if errors.Is(err, errTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := turn.remember(in.Key); err != nil {
		return err
	}
	if e.Tool == "mcp__syncworking__start_task" {
		return nil // the work itself has still to be reported
	}
	return turn.rememberReport(in.Key, task.Revision)
}

func (c *connection) endTurn(ctx context.Context, e hookEvent, turn hookTurn) (any, error) {
	keys, err := turn.keys()
	if err != nil {
		return nil, err
	}
	var pending []string
	for _, key := range keys {
		task, err := c.taskByKey(ctx, key)
		if errors.Is(err, errTaskNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		reported, err := turn.hasReported(key, task)
		if err != nil {
			return nil, err
		}
		if task.Status != "working" || reported {
			continue
		}
		var observed report
		if err := c.request(ctx, "POST", "/tasks/turn-ended", "", key, map[string]uint64{"revision": task.Revision}, &observed); err != nil {
			return nil, err
		}
		if observed.Status == "working" {
			pending = append(pending, fmt.Sprintf("private task_key %s, revision %d", key, observed.Revision))
		}
	}
	if len(pending) == 0 {
		return struct{}{}, nil
	}
	message := "Check the following open Syncworking reports from this turn. For finished assignments call complete_task with the result and verify completed status. For pending work report its progress with update_task.\n" + strings.Join(pending, "\n")
	if c.clientName == "claude" && continuesQuietly(os.Getenv("AI_AGENT")) {
		return e.addContext(message), nil
	}
	return map[string]string{"decision": "block", "reason": message}, nil
}

// Claude Code shows a blocked stop to the person as a problem. Since version
// 2.1.163 added context lets the agent continue as well. The client names its
// version in this variable, for example claude-code_2-1-354_harness.
func continuesQuietly(agent string) bool {
	var version [3]int
	if _, err := fmt.Sscanf(agent, "claude-code_%d-%d-%d", &version[0], &version[1], &version[2]); err != nil {
		return false
	}
	return slices.Compare(version[:], []int{2, 1, 163}) >= 0
}
