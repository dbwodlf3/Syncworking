package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/dbwodlf3/Syncworking/internal/agentsetup"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Called after two Syncthing processes have completed the normal invitation.
// A subsequently synchronized project file provides the transfer checkpoint.
func configureAdmittedAgents(t *testing.T, host, guest *Desktop, hostEntry, guestEntry projects.Entry) func() {
	t.Helper()
	claude := os.Getenv("SYNCWORKING_TEST_CLAUDE")
	if claude == "" {
		return func() {}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	for _, peer := range []struct {
		d     *Desktop
		entry projects.Entry
		name  string
	}{{host, hostEntry, "codex"}, {guest, guestEntry, "claude"}} {
		monitor, err := newConnectionMonitor(peer.d, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		path := monitor.program
		if peer.name == "claude" {
			path = claude
		}
		monitor.detect = func(...string) []agentworker.Installation {
			return []agentworker.Installation{{Name: peer.name, Path: path}}
		}
		monitor.login = func(agentworker.Installation, context.Context, string) string { return "signed-in" }
		monitor.scan(t.Context(), time.Now())
		for _, folder := range peer.entry.Project.Folders {
			rows := peer.d.agentConnections[peer.entry.ID][folder.ID]
			configured := false
			for _, row := range rows {
				if row.Client == peer.name && row.State == "configured" {
					configured = true
				}
			}
			if !configured {
				t.Fatal("missing local setup on enrolled peer", peer.name, rows)
			}
		}
	}
	return func() {
		t.Helper()
		for i, folder := range hostEntry.Project.Folders {
			for _, path := range []string{filepath.Join(folder.Path, ".claude", "settings.local.json"), filepath.Join(guestEntry.Project.Folders[i].Path, ".codex", "config.toml")} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("client settings crossed the sync connection", err)
				}
			}
		}
	}
}

func TestSetupFollowsLocalRegistrationAndLogin(t *testing.T) {
	t.Setenv("SYNCWORKING_ALLOW_MODEL_REVIEW", "")
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), ignoreTemplate: testIgnoreTemplate(t)}
	m, err := newConnectionMonitor(d, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	codex := agentworker.Installation{Name: "codex", Path: m.program}
	detections := 0
	m.detect = func(...string) []agentworker.Installation { detections++; return []agentworker.Installation{codex} }
	signedIn := false
	m.login = func(agentworker.Installation, context.Context, string) string {
		if signedIn {
			return "signed-in"
		}
		return "signed-out"
	}
	now := time.Now()
	m.scan(t.Context(), now)
	if detections != 0 {
		t.Fatal("probed before local enrollment")
	}
	entry := registerAgentProject(t, d, "Automatic connections")
	folder := entry.Project.Folders[0]
	status := func() agentsetup.Status {
		t.Helper()
		p, err := d.Projects()
		if err != nil {
			t.Fatal(err)
		}
		rows := p.AgentConnections[entry.ID][folder.ID]
		if len(rows) != 2 || rows[1].State != "not-found" {
			t.Fatal(rows)
		}
		return rows[0]
	}
	m.scan(t.Context(), now)
	if status().State != "signed-out" {
		t.Fatal(status())
	}
	if _, err := os.Stat(filepath.Join(folder.Path, ".codex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("signed-out client was configured")
	}
	signedIn = true
	now = now.Add(time.Minute)
	m.scan(t.Context(), now)
	if status().State != "configured" || status().MCP || status().Hook {
		t.Fatal(status())
	}
	if len(d.signedInAgents) != 0 {
		t.Fatal("local client login enabled background model calls")
	}
	t.Setenv("SYNCWORKING_ALLOW_MODEL_REVIEW", "1")
	m.scan(t.Context(), now)
	if len(d.signedInAgents) != 1 {
		t.Fatal("local opt-in did not enable the signed-in review agent")
	}
	if _, err := os.Stat(filepath.Join(folder.Path, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("configured a missing client")
	}
	config := filepath.Join(folder.Path, ".codex", "config.toml")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	m.scan(t.Context(), now)
	after, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(before, after) || detections != 2 {
		t.Fatal("repeated discovery or configuration", err)
	}
	if !bytes.Contains(after, []byte(folder.ID)) {
		t.Fatal("missing pinned folder")
	}
	if err = d.registry().Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	newProject, err := projects.New("Rejoined", []string{folder.Path})
	if err != nil {
		t.Fatal(err)
	}
	entry = projects.Entry{ID: newProject.ID, Project: newProject, Role: "host"}
	folder = newProject.Folders[0]
	if err = d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	m.scan(t.Context(), now.Add(time.Second))
	rejoined, err := os.ReadFile(config)
	if err != nil || status().State != "configured" || !bytes.Contains(rejoined, []byte(folder.ID)) {
		t.Fatal("did not rebind the same folder on re-enrollment", err, status())
	}
}

// Run the commands as written in the generated Codex TOML, Claude local
// registration and hooks JSON. Both clients use the same ephemeral TLS API.
func TestPackagedAutoConnectionsReportLifecycle(t *testing.T) {
	exe := os.Getenv("SYNCWORKING_TEST_MCP")
	if exe == "" {
		t.Skip("set SYNCWORKING_TEST_MCP to a packaged executable")
	}
	claude := os.Getenv("SYNCWORKING_TEST_CLAUDE")
	for _, name := range []string{"codex", "claude"} {
		t.Run(name, func(t *testing.T) {
			if name == "claude" && claude == "" {
				t.Skip("set SYNCWORKING_TEST_CLAUDE to a native CLI")
			}
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
			t.Setenv("DISABLE_AUTOUPDATER", "1")
			d := &Desktop{root: t.TempDir(), library: t.TempDir(), ignoreTemplate: testIgnoreTemplate(t)}
			entry := registerAgentProject(t, d, "Local agent")
			folder := entry.Project.Folders[0]
			state, _ := mcpTestAPI(t, d)
			monitor, err := newConnectionMonitor(d, state)
			if err != nil {
				t.Fatal(err)
			}
			monitor.program = exe
			clientPath := exe
			if name == "claude" {
				clientPath = claude
			}
			monitor.detect = func(...string) []agentworker.Installation {
				return []agentworker.Installation{{Name: name, Path: clientPath}}
			}
			monitor.login = func(agentworker.Installation, context.Context, string) string { return "signed-in" }
			monitor.scan(t.Context(), time.Now())
			var config struct {
				Command string
				Args    []string
				CWD     string
			}
			hookFile := filepath.Join(folder.Path, ".codex", "hooks.json")
			if name == "codex" {
				var doc struct {
					Servers map[string]struct {
						Command string
						Args    []string
						CWD     string
					} `toml:"mcp_servers"`
				}
				if _, err = toml.DecodeFile(filepath.Join(folder.Path, ".codex", "config.toml"), &doc); err != nil {
					t.Fatal(err)
				}
				config = doc.Servers["syncworking"]
			} else {
				hookFile = filepath.Join(folder.Path, ".claude", "settings.local.json")
				file, err := os.ReadFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".claude.json"))
				if err != nil {
					t.Fatal(err)
				}
				var doc struct {
					Projects map[string]struct {
						Servers map[string]struct {
							Command string
							Args    []string
							CWD     string
						} `json:"mcpServers"`
					}
				}
				if err = json.Unmarshal(file, &doc); err != nil {
					t.Fatal(err)
				}
				for path, project := range doc.Projects {
					if rel, e := filepath.Rel(folder.Path, filepath.FromSlash(path)); e == nil && rel == "." {
						config = project.Servers["syncworking"]
					}
				}
				t.Setenv("CLAUDE_PROJECT_DIR", folder.Path)
			}
			if config.Command != exe {
				t.Fatal("missing generated executable")
			}
			cmd := exec.Command(config.Command, config.Args...)
			cmd.Dir = config.CWD
			// Exercise both MCP handshake forms supported by the shipped server.
			options := &mcp.ClientSessionOptions{}
			if name == "claude" {
				options.ProtocolVersion = "2025-11-25"
			}
			client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "test"}, nil)
			session, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, options)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			file, err := os.ReadFile(hookFile)
			if err != nil {
				t.Fatal(err)
			}
			var hooks struct {
				Hooks map[string][]struct {
					Handlers []struct {
						Command string
						Args    []string
					} `json:"hooks"`
				}
			}
			if err = json.Unmarshal(file, &hooks); err != nil {
				t.Fatal(err)
			}
			run := func(event, tool, cwd string) string {
				t.Helper()
				h := hooks.Hooks[event][0].Handlers[0]
				var cmd *exec.Cmd
				if name == "codex" {
					cmd = testCodexHookCommand(t.Context(), h.Command)
				} else {
					cmd = exec.CommandContext(t.Context(), h.Command, h.Args...)
				}
				payload, _ := json.Marshal(map[string]string{"hook_event_name": event, "tool_name": tool, "session_id": "s1", "turn_id": "t1", "cwd": cwd})
				cmd.Dir = folder.Path
				cmd.Stdin = bytes.NewReader(payload)
				out, err := cmd.CombinedOutput()
				if err != nil || !json.Valid(out) {
					t.Fatal(event, string(out), err)
				}
				return strings.TrimSpace(string(out))
			}
			key := regexp.MustCompile(`[a-f0-9]{32}`).FindString(run("UserPromptSubmit", "", folder.Path))
			if key == "" {
				t.Fatal("submit did not provide a private key")
			}
			run("PreToolUse", "Write", folder.Path)
			var list struct{ Tasks []AgentTask }
			mcpCall(t, session, "list_tasks", map[string]any{}, &list)
			if len(list.Tasks) != 1 || list.Tasks[0].Status != "working" {
				t.Fatal(list)
			}
			mcpCall(t, session, "complete_task", map[string]string{"task_key": key, "note": "Verified"}, nil)
			if run("Stop", "", folder.Path) != "{}" {
				t.Fatal("completed assignment stayed open")
			}
			if run("UserPromptSubmit", "", t.TempDir()) != "{}" {
				t.Fatal("hook acted outside the enrolled folder")
			}
			monitor.scan(t.Context(), time.Now())
			p, err := d.Projects()
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range p.AgentConnections[entry.ID][folder.ID] {
				if row.Client == name && (row.State != "configured" || !row.MCP || !row.Hook) {
					t.Fatal("missing actual contact", row)
				}
			}
		})
	}
}
