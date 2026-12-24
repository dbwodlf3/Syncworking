package desktop

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// hookClient plays the hook events of one Codex or Claude Code session.
type hookClient struct {
	t                  *testing.T
	client, state, dir string
	session, turn      string
	version            string // What Claude Code says about itself.
}

func (h *hookClient) run(name, tool, key string) string {
	h.t.Helper()
	event := map[string]any{"hook_event_name": name, "tool_name": tool}
	if key != "" {
		event["tool_input"] = map[string]string{"task_key": key}
	}
	return h.send(event)
}

func (h *hookClient) send(event map[string]any) string {
	h.t.Helper()
	event["cwd"], event["session_id"] = h.dir, h.session
	if h.client == "codex" && event["turn_id"] == nil {
		event["turn_id"] = h.turn
	}
	input, err := json.Marshal(event)
	if err != nil {
		h.t.Fatal(err)
	}
	cmd := mcpTestCommand(h.t, h.state, "", h.dir, "-task-hook", h.client)
	cmd.Env = append(cmd.Env, "AI_AGENT="+h.version)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil || !json.Valid(out) {
		h.t.Fatal(event["hook_event_name"], string(out), err)
	}
	return strings.TrimSpace(string(out))
}

func TestHooksFollowTheSession(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			t.Parallel()
			d := &Desktop{root: t.TempDir(), library: t.TempDir()}
			entry := registerAgentProject(t, d, "Follow-ups")
			dir, state := entry.Project.Folders[0].Path, t.TempDir()
			server, err := startAgentAPI(d, state, "0")
			if err != nil {
				t.Fatal(err)
			}
			h := &hookClient{t: t, client: client, state: state, dir: dir, session: "one", turn: "first"}
			titles := func(want ...string) []ProjectTask {
				t.Helper()
				rows, err := d.ProjectTasks(entry.ID)
				if err != nil || len(rows) != len(want) {
					t.Fatal(rows, err)
				}
				for i, title := range want {
					if rows[i].Title != title {
						t.Fatal(rows)
					}
				}
				return rows
			}
			key := strings.Repeat("7", 32)
			session := mcpSession(t, d, dir)
			h.run("UserPromptSubmit", "", "")
			mcpCall(t, session, "start_task", map[string]any{"task_key": key, "agent": "Editor", "title": "Fix the importer"}, nil)
			h.run("PostToolUse", "mcp__syncworking__start_task", key)
			if out := h.run("Stop", "", ""); !strings.Contains(out, key) {
				t.Fatal("an assignment without any report was not questioned", out)
			}
			mcpCall(t, session, "update_task", map[string]any{"task_key": key, "note": "Continues tomorrow"}, nil)
			h.run("PostToolUse", "mcp__syncworking__update_task", key)
			if out := h.run("Stop", "", ""); out != "{}" || titles("Fix the importer")[0].AwaitingReport {
				t.Fatal("the report of this turn was requested again", out)
			}
			// A follow-up continues the open assignment and has to report on it.
			h.turn = "second"
			if out := h.run("UserPromptSubmit", "", ""); !strings.Contains(out, key) || strings.Index(out, key) > strings.Index(out, "For a new shared assignment") {
				t.Fatal("the key for new work comes before the one that continues", out)
			}
			h.run("PreToolUse", "Bash", "")
			titles("Fix the importer")
			if out := h.run("Stop", "", ""); !strings.Contains(out, key) {
				t.Fatal("the resumed assignment was not questioned", out)
			}
			mcpCall(t, session, "complete_task", map[string]any{"task_key": key, "note": "Fixed"}, nil)
			h.run("PostToolUse", "mcp__syncworking__complete_task", key)
			// Unnamed work opens one report for the session.
			for _, turn := range []string{"third", "fourth"} {
				h.turn = turn
				h.run("UserPromptSubmit", "", "")
				h.run("PreToolUse", "PowerShell", "")
				titles("Work in shared folder", "Fix the importer")
			}
			if out := h.run("Stop", "", ""); out == "{}" {
				t.Fatal("unnamed work ended without a report")
			}

			// Closing the app must not get in the way of the agent's work.
			server.Close()
			h.session, h.turn = "two", "first"
			if out := h.run("UserPromptSubmit", "", ""); !strings.Contains(out, "reports for this shared folder are paused") {
				t.Fatal("the prompt does not mention that reports are paused", out)
			}
			for _, name := range []string{"PreToolUse", "Stop"} {
				if out := h.run(name, "Edit", ""); out != "{}" {
					t.Fatal(name, out)
				}
			}
			if server, err = startAgentAPI(d, state, "0"); err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			h.run("PreToolUse", "Edit", "")
			titles("Work in shared folder", "Work in shared folder", "Fix the importer")
		})
	}
}

func TestHooksRegisterOnlySharedWork(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Run(client, func(t *testing.T) {
			t.Parallel()
			d := &Desktop{root: t.TempDir(), library: t.TempDir()}
			entry := registerAgentProject(t, d, "Harvest")
			folder, state := entry.Project.Folders[0].Path, t.TempDir()
			server, err := startAgentAPI(d, state, "0")
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			docs := filepath.Join(folder, "docs")
			if err := os.Mkdir(docs, 0700); err != nil {
				t.Fatal(err)
			}
			h := &hookClient{t: t, client: client, state: state, dir: docs, session: "one", turn: "first"}
			use := func(tool, field, value, subagent string) string {
				t.Helper()
				event := map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": map[string]string{field: value}}
				if subagent != "" {
					event["agent_id"], event["agent_type"] = subagent, "worker"
					if client == "codex" {
						event["turn_id"] = "turn of " + subagent
					}
				}
				return h.send(event)
			}
			tasks := func(want int, when string) {
				t.Helper()
				if rows, err := d.ProjectTasks(entry.ID); err != nil || len(rows) != want {
					t.Fatal(when, rows, err)
				}
			}
			key := regexp.MustCompile("[0-9a-f]{32}").FindString(h.run("UserPromptSubmit", "", ""))

			outside, begin := t.TempDir(), time.Now()
			if runtime.GOOS == "windows" {
				if out := use("Write", "file_path", `\\192.0.2.1`+`\share\plan.md`, ""); out != "{}" || time.Since(begin) > 10*time.Second {
					t.Fatal("looked for a server before anybody allowed the edit", out, time.Since(begin))
				}
			}
			for _, call := range [][3]string{
				{"Bash", "command", "ls && git status --short"},
				{"Write", "file_path", filepath.Join(outside, "plans", "new", "plan.md")},
				{"Edit", "file_path", folder + " copy" + string(filepath.Separator) + "guide.md"},
				{"NotebookEdit", "notebook_path", filepath.Join(outside, "try.ipynb")},
			} {
				if out := use(call[0], call[1], call[2], ""); out != "{}" {
					t.Fatal(call, out)
				}
			}
			tasks(0, "other work was announced")
			if out := h.run("Stop", "", ""); out != "{}" {
				t.Fatal("reading had to be reported", out)
			}

			// A subagent shares the assignment, but only the main agent reports it.
			if out := h.send(map[string]any{"hook_event_name": "UserPromptSubmit", "agent_id": "a1"}); out != "{}" {
				t.Fatal("a subagent received a key of its own", out)
			}
			for _, subagent := range []string{"a1", "a2"} {
				if out := use("Write", "file_path", filepath.Join(folder, "src", "new", "harvest.js"), subagent); out != "{}" {
					t.Fatal("a subagent was asked for a report", out)
				}
			}
			tasks(1, "the work of the subagents is not announced once")
			if out := use("Bash", "command", "npm test", ""); out != "{}" {
				t.Fatal(out)
			}
			tasks(1, "the main agent does not continue the assignment")

			for version, quiet := range map[string]bool{"": false, "claude-code_2-1-162_agent": false, "claude-code_2-1-163_harness": client == "claude"} {
				h.version = version
				out := h.run("Stop", "", "")
				if key == "" || !strings.Contains(out, key) || strings.Contains(out, "additionalContext") != quiet || strings.Contains(out, `"decision":"block"`) == quiet {
					t.Fatal(version, out)
				}
			}
		})
	}
}
