package taskmcp

import (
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
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Decode only lifecycle metadata. Prompts, transcripts, patches and final
// messages are never used as shared titles or reports.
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

func (e hookEvent) applies() bool {
	if e.Continued || e.AgentID != "" {
		return false
	}
	switch e.Name {
	case "UserPromptSubmit", "Stop":
		return true
	case "PreToolUse":
		switch e.Tool {
		case "Bash", "exec_command", "apply_patch", "Edit", "Write", "MultiEdit", "NotebookEdit":
			return true
		}
	case "PostToolUse":
		switch e.Tool {
		case "mcp__syncworking__start_task", "mcp__syncworking__update_task", "mcp__syncworking__complete_task":
			return true
		}
	}
	return false
}

type hookTurn struct {
	key        string
	directory  string
	sessionDir string
}

func (c *connection) hookTurn(state, client string, e hookEvent) (hookTurn, error) {
	slot := manifest.ScopedID("hook-"+client, c.folderPath, e.Session+"\x00"+e.Turn)
	dir := filepath.Join(state, "task-hooks")
	var key string
	if e.Turn != "" {
		mac := hmac.New(sha256.New, []byte(c.token))
		mac.Write([]byte("Syncworking task hook " + slot))
		key = hex.EncodeToString(mac.Sum(nil)[:16])
	} else {
		// Claude Code has a session ID but no turn ID. Only the submit
		// event rotates this session's key. Other events resume it.
		file := filepath.Join(dir, slot+".json")
		if e.Name == "UserPromptSubmit" {
			var random [16]byte
			rand.Read(random[:])
			key = hex.EncodeToString(random[:])
			if err := os.MkdirAll(dir, 0700); err != nil {
				return hookTurn{}, err
			}
			if err := atomicfile.WriteJSON(file, key); err != nil {
				return hookTurn{}, err
			}
		} else if _, err := manifest.Read(file, &key); err != nil {
			return hookTurn{}, err
		}
	}
	if !projects.ValidID(key) {
		return hookTurn{}, errors.New("the task hook has no private key for this turn; enable UserPromptSubmit in the project hook settings")
	}
	return hookTurn{key: key, directory: filepath.Join(dir, manifest.ScopedID("hook-tasks", slot, key)),
		sessionDir: filepath.Join(dir, manifest.ScopedID("session-"+client, c.folderPath, e.Session))}, nil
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

func writeKeyReceipt(dir, key string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	id := manifest.ScopedID("hook-receipt", filepath.Base(dir), key)
	return atomicfile.WriteJSON(filepath.Join(dir, "task-"+id+".json"), key)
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

func (c *connection) taskHook(ctx context.Context, state, client string, input io.Reader, output io.Writer) error {
	var e hookEvent
	if err := json.NewDecoder(input).Decode(&e); err != nil {
		return errors.New("invalid task hook event")
	}
	emit := json.NewEncoder(output).Encode
	addContext := func(message string) error {
		return emit(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": e.Name, "additionalContext": message}})
	}
	if !e.applies() {
		return emit(struct{}{})
	}
	if e.Session == "" || !filepath.IsAbs(e.CWD) {
		return errors.New("the task hook requires the session ID and its absolute working directory")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.workspace = e.CWD
	if err := c.bind(ctx); err != nil {
		if c.expectedFolder != "" && errors.Is(err, errFolderInactive) {
			return emit(struct{}{})
		}
		return err
	}
	turn, err := c.hookTurn(state, client, e)
	if err != nil {
		return err
	}
	if e.Name == "PostToolUse" {
		// A resumed assignment can use its original private key. Follow it
		// only after verifying that the corresponding report exists.
		var in struct {
			Key string `json:"task_key"`
		}
		if json.Unmarshal(e.Input, &in) != nil {
			return emit(struct{}{})
		}
		in.Key = normalizedTaskKey(in.Key)
		if !projects.ValidID(in.Key) {
			return emit(struct{}{})
		}
		if _, err := c.taskByKey(ctx, in.Key); errors.Is(err, errTaskNotFound) {
			return emit(struct{}{})
		} else if err != nil {
			return err
		}
		if err := turn.remember(in.Key); err != nil {
			return err
		}
		return emit(struct{}{})
	}
	if e.Name == "UserPromptSubmit" {
		message := fmt.Sprintf("For a new shared assignment, use syncworking start_task with private task_key %s, a descriptive title and relative paths before doing the work. For a continuing assignment, use its original key. Confirm completion with complete_task before the final response.", turn.key)
		var inbox agentapi.TaskQuestions
		if err := c.request(ctx, "POST", c.folderPath+"/task-questions/list_task_questions", "", "", agentapi.QuestionFilter{Inbox: true}, &inbox); err != nil {
			return err
		}
		if len(inbox.Questions) != 0 {
			message += fmt.Sprintf(" This PC has %d task question(s) to review. Read list_task_questions with inbox=true. For completion questions, check the actual assignment and answer with its task_revision, outcome and evidence. Use completed only when the whole task is verified.", len(inbox.Questions))
		}
		var jobs handoff.List
		if err := c.request(ctx, "POST", c.folderPath+"/handoffs/list_handoffs", "", "", handoff.Filter{LocalOnly: true}, &jobs); err != nil {
			return err
		}
		for _, job := range jobs.Handoffs {
			if job.LocalWorker && job.Service == "" && (job.Status == "requested" || job.Status == "working" || job.Status == "issue") {
				message += " This PC has a compute handoff to review or resume. Call list_handoffs with local_only=true and get_handoff for its latest report and reply."
				break
			}
		}
		keys, err := readKeyReceipts(turn.sessionDir, "", nil)
		if err != nil {
			return err
		}
		for _, key := range keys {
			t, err := c.taskByKey(ctx, key)
			if errors.Is(err, errTaskNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if t.Status == "completed" {
				id := manifest.ScopedID("hook-receipt", filepath.Base(turn.sessionDir), key)
				if err := os.Remove(filepath.Join(turn.sessionDir, "task-"+id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			} else {
				message += fmt.Sprintf(" This session has open task %s at revision %d. Check list_tasks for its checkpoint. To resume it use its original private task_key %s.", t.ID, t.Revision, key)
			}
		}
		return addContext(message)
	}
	keys, err := turn.keys()
	if err != nil {
		return err
	}
	var pending []string
	for _, key := range keys {
		task, err := c.taskByKey(ctx, key)
		if errors.Is(err, errTaskNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if e.Name == "PreToolUse" {
			return emit(struct{}{})
		}
		if task.Status == "working" {
			var observed report
			if err := c.request(ctx, "POST", c.folderPath+"/tasks/turn-ended", "", key, map[string]uint64{"revision": task.Revision}, &observed); err != nil {
				return err
			}
			if observed.Status == "working" {
				pending = append(pending, fmt.Sprintf("private task_key %s, revision %d", key, observed.Revision))
			}
		}
	}
	if e.Name == "PreToolUse" {
		label := "Codex"
		if client == "claude" {
			label = "Claude Code"
		}
		task, err := c.registerTask(ctx, startInput{TaskKey: turn.key, Agent: label, Title: "Work in shared folder"}, true)
		if err != nil {
			return err
		}
		if err := turn.remember(turn.key); err != nil {
			return err
		}
		return addContext(fmt.Sprintf("Syncworking registered this assignment. Give it a descriptive title and paths with start_task using the same private task_key %s. Its current revision is %d.", turn.key, task.Revision))
	}
	if len(pending) != 0 {
		return emit(map[string]string{"decision": "block", "reason": "Check the following open Syncworking reports from this turn. For finished assignments call complete_task with the result and verify completed status. For pending work report its progress with update_task.\n" + strings.Join(pending, "\n")})
	}
	return emit(struct{}{})
}
