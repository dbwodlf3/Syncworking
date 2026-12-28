package agentsetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
)

// This test executable stands in for the Claude CLI, which edits its private
// registration for the directory it runs in.
func TestMain(m *testing.M) {
	if os.Getenv("SYNCWORKING_FIXTURE_ARGS") != "" {
		_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		os.Exit(0)
	}
	if os.Getenv("SYNCWORKING_FIXTURE_CLAUDE") == "" {
		os.Exit(m.Run())
	}
	file := claudeConfigFile()
	doc := map[string]any{}
	if data, err := os.ReadFile(file); err == nil && json.Unmarshal(data, &doc) != nil {
		os.Exit(2)
	}
	args := os.Args[slices.Index(os.Args, "mcp"):]
	folder, _ := os.Getwd()
	servers := map[string]any{}
	switch {
	case len(args) == 6 && args[1] == "add-json":
		servers[args[4]] = json.RawMessage(args[5])
	case len(args) != 5 || args[1] != "remove":
		os.Exit(3)
	}
	doc["projects"] = map[string]any{filepath.ToSlash(folder): map[string]any{"mcpServers": servers}}
	data, err := json.Marshal(doc)
	if err != nil || os.WriteFile(file, data, 0600) != nil {
		os.Exit(4)
	}
}

func endpoint(t *testing.T) Endpoint {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Endpoint{Program: program, StateDir: t.TempDir(), FolderID: strings.Repeat("a", 32) + "-files", Folder: t.TempDir()}
}

var none Endpoint // No earlier setup.

func write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCodexMergesAndUpgradesOnlyItsConfiguration(t *testing.T) {
	ep := endpoint(t)
	config := filepath.Join(ep.Folder, ".codex", "config.toml")
	hooks := filepath.Join(ep.Folder, ".codex", "hooks.json")
	const original = "# keep my comment\r\n[features]\r\nhooks = true\r\n[mcp_servers.other]\r\nurl = 'https://example.invalid/mcp'\r\n"
	write(t, config, original)
	write(t, hooks, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"keep-me"}]}]},"keep":9007199254740993}`)
	client := agentworker.Installation{Name: "codex"}
	run := func(previous Endpoint) {
		t.Helper()
		if state := Configure(t.Context(), client, ep, previous); state != "configured" {
			t.Fatal(state)
		}
	}
	run(none)
	configured, handlers := read(t, config), read(t, hooks)
	if !bytes.HasPrefix(configured, []byte(original)) || bytes.Count(configured, []byte(blockStart[:len(blockStart)-1])) != 1 ||
		!bytes.Contains(handlers, []byte("keep-me")) || !bytes.Contains(handlers, []byte("9007199254740993")) {
		t.Fatal("existing client settings were lost")
	}
	run(none)
	if !bytes.Equal(configured, read(t, config)) || !bytes.Equal(handlers, read(t, hooks)) {
		t.Fatal("duplicate or rewritten setup")
	}
	previous := ep
	ep.FolderID = strings.Repeat("b", 32) + "-files"
	run(previous)
	if bytes.Contains(read(t, config), []byte(previous.FolderID)) || bytes.Contains(read(t, hooks), []byte(previous.FolderID)) {
		t.Fatal("stale registration")
	}
}

func git(t *testing.T, folder string, args ...string) {
	t.Helper()
	if err := exec.CommandContext(t.Context(), "git", append([]string{"-C", folder}, args...)...).Run(); err != nil {
		t.Fatal(args, err)
	}
}

func TestTrackedSettingsStayPrivate(t *testing.T) {
	const original = "# Project-owned settings\n"
	codex := agentworker.Installation{Name: "codex"}
	checkout := t.TempDir()
	git(t, checkout, "init", "--quiet")
	for _, test := range []struct {
		name     string
		existing map[string]string
		tracked  bool
		noGit    bool
		want     string
		ignored  int
	}{
		{name: "new settings", want: "configured"},
		{name: "new settings without Git", noGit: true, want: "configured"},
		{name: "own settings", existing: map[string]string{"config.toml": original}, want: "configured", ignored: 1},
		{name: "own settings without Git", existing: map[string]string{"config.toml": original}, noGit: true, want: "git-unavailable"},
		{name: "tracked settings", existing: map[string]string{"config.toml": original}, tracked: true, want: "not-ignored"},
		{name: "own ignore file", existing: map[string]string{".gitignore": "*\n"}, want: "configured"},
		{name: "custom rule order", existing: map[string]string{".gitignore": "/.gitignore\n/hooks.json\n/config.toml\n"}, want: "configured"},
		{name: "commented rules without Git", existing: map[string]string{".gitignore": "# /hooks.json /config.toml\n"}, noGit: true, want: "git-unavailable"},
		{name: "ignore file without the settings", existing: map[string]string{".gitignore": "/other\n"}, want: "not-ignored"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ep := endpoint(t)
			ep.Folder = filepath.Join(checkout, strings.ReplaceAll(test.name, " ", "-"))
			dir := filepath.Join(ep.Folder, ".codex")
			if err := os.Mkdir(ep.Folder, 0700); err != nil {
				t.Fatal(err)
			}
			for name, content := range test.existing {
				write(t, filepath.Join(dir, name), content)
				if test.tracked {
					git(t, ep.Folder, "add", "--force", "--", ".codex/"+name)
				}
			}
			if test.noGit {
				t.Setenv("PATH", t.TempDir())
			}
			if state := Configure(t.Context(), codex, ep, none); state != test.want {
				t.Fatal(state)
			}
			if test.want == "configured" {
				if test.noGit {
					previous := ep
					ep.FolderID = strings.Repeat("b", 32) + "-files"
					if state := Configure(t.Context(), codex, ep, previous); state != "configured" {
						t.Fatal("could not renew the settings", state)
					}
				}
				if err := Remove(t.Context(), codex, ep); err != nil {
					t.Fatal(err)
				}
			}
			for name, content := range test.existing {
				if string(read(t, filepath.Join(dir, name))) != content {
					t.Fatal("changed", name)
				}
			}
			// The generated ignore file stays with settings of the person.
			left, err := os.ReadDir(dir)
			if len(left) != len(test.existing)+test.ignored || (err != nil && !errors.Is(err, os.ErrNotExist)) {
				t.Fatal("left generated files behind", left, err)
			}
		})
	}
}

func TestDisconnectPreservesCustomizedHookSettings(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		ep := endpoint(t)
		generated, err := mergedHooks(nil, nil, ep, none, client)
		if err != nil {
			t.Fatal(err)
		}
		for _, edit := range []struct{ before, after string }{
			{quoted(hookMessage), quoted("my message")},
			{quoted(toolMatcher(agentapi.EditTools)), quoted("^Write$")},
			{quoted(toolMatcher(agentapi.EditTools)), `["Write"]`},
			{`"type": "command"`, `"timeout": 42, "type": "command"`},
		} {
			changed := strings.Replace(string(generated), edit.before, edit.after, 1)
			left, kept := withoutHooks([]byte(changed), ep, client)
			if !kept || !bytes.Contains(left, []byte(edit.after)) || bytes.Count(left, []byte("-task-hook")) != 1 {
				t.Errorf("%s lost the user's change %s or kept unmodified hooks: %s", client, edit.after, left)
			}
		}
	}
}

func TestClaudeUserRegistrationOutsideAllShares(t *testing.T) {
	other := t.TempDir()
	configDir := filepath.Join(other, "client-settings")
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	ep := endpoint(t)
	run := func() string {
		return Configure(t.Context(), agentworker.Installation{Name: "claude"}, ep, none, other)
	}
	if state := run(); state != "conflict" {
		t.Fatal("would create private CLI settings in a different share", state)
	}
	file := filepath.Join(configDir, ".claude.json")
	write(t, file, "{}")
	if state := run(); state != "conflict" || string(read(t, file)) != "{}" {
		t.Fatal("would edit existing private CLI settings in a different share", state)
	}
	if _, err := os.Lstat(filepath.Join(ep.Folder, ".claude")); !os.IsNotExist(err) {
		t.Fatal("created partial project settings", err)
	}
}

func TestHandWrittenHooksCount(t *testing.T) {
	ep := endpoint(t)
	for _, test := range []struct {
		name, client, state, command string
		args                         []string
		want                         string
	}{
		{name: "name on the path", client: "codex", command: "Syncworking mcp -task-hook codex", want: "configured"},
		{name: "quoted path", client: "codex", command: `"` + ep.Program + `" mcp -task-hook codex`, want: "configured"},
		{name: "single quotes", client: "codex", command: "'" + ep.Program + "' mcp --task-hook=codex", want: "configured"},
		{name: "PowerShell call", client: "claude", command: "& '" + ep.Program + "' mcp -task-hook claude", want: "configured"},
		{name: "separate arguments", client: "claude", command: ep.Program, args: []string{"mcp", "-task-hook", "claude"}, want: "configured"},
		{name: "folder ID", client: "codex", command: "syncworking.exe mcp -folder-id " + ep.FolderID + " -task-hook codex", want: "configured"},
		{name: "Linux agent", client: "codex", state: ep.StateDir, command: "Syncworking mcp -state-dir '" + ep.StateDir + "' -api-port 22255 -task-hook codex", want: "configured"},
		{name: "another instance", client: "codex", state: ep.StateDir, command: "Syncworking mcp -task-hook codex", want: "conflict"},
		{name: "another program", client: "codex", command: `"` + filepath.Join(ep.Folder, "Syncworking.exe") + `" mcp -task-hook codex`, want: "conflict"},
		{name: "another client", client: "codex", command: "Syncworking mcp -task-hook claude", want: "conflict"},
		{name: "another folder", client: "codex", command: "Syncworking mcp -folder-id " + strings.Repeat("b", 32) + "-files -task-hook codex", want: "conflict"},
		{name: "wrapped", client: "codex", command: "sh -c 'Syncworking mcp -task-hook codex'", want: "conflict"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			t.Setenv("SYNCWORKING_FIXTURE_CLAUDE", "1")
			ep := ep
			ep.Folder, ep.StateDir = t.TempDir(), test.state
			file, handler := ".codex/hooks.json", `{"type":"command","command":`+quoted(test.command)
			if test.args != nil {
				handler += `,"args":` + quoted(test.args)
			}
			if test.client == "claude" {
				file = ".claude/settings.local.json"
			}
			file = filepath.Join(ep.Folder, filepath.FromSlash(file))
			original := `{"hooks":{"Stop":[{"hooks":[` + handler + `}]}]}}`
			write(t, file, original)
			client := agentworker.Installation{Name: test.client, Path: ep.Program}
			if state := Configure(t.Context(), client, ep, none); state != test.want {
				t.Fatal(state)
			}
			if got := string(read(t, file)); test.want == "conflict" && got != original || strings.Count(got, `"Stop"`) != 1 || !strings.Contains(got, quoted(test.command)) {
				t.Fatal("changed or repeated the hook", got)
			}
			if test.want == "configured" {
				if err := Remove(t.Context(), client, ep); !errors.Is(err, ErrKept) || string(read(t, file)) != original {
					t.Fatal("removed more than the generated settings", err)
				}
			}
		})
	}
}

// The hooks of a person keep their order, layout and spelling through a setup,
// its renewal and its removal.
func TestSettingsKeepTheirText(t *testing.T) {
	const spaces = `{
    "permissions": {"allow": ["Bash(go test:*)"]},
    "hooks": {
        "Stop": [
            {
                "hooks": [{"command": "test a && b > c", "type": "command"}]
            }
        ]
    },
    "keep": 9007199254740993
}
`
	client := agentworker.Installation{Name: "codex"}
	for name, original := range map[string]string{
		"spaces":     spaces,
		"tabs":       strings.ReplaceAll(spaces, "    ", "\t"),
		"CRLF":       strings.ReplaceAll(spaces, "\n", "\r\n"),
		"BOM":        byteOrderMark + spaces,
		"one line":   `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a && b"}]}]},"keep":"<b>"}`,
		"no hooks":   "{\n  \"model\": \"example\"\n}",
		"other hook": `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "a"}]}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			ep := endpoint(t)
			file := filepath.Join(ep.Folder, ".codex", "hooks.json")
			write(t, file, original)
			check := func() {
				t.Helper()
				text := string(read(t, file))
				rest := original
				for i := range len(text) {
					if rest != "" && text[i] == rest[0] {
						rest = rest[1:]
					}
				}
				if rest != "" {
					t.Fatalf("lost %q in\n%s", rest, text)
				}
				if strings.Contains(original, "\r\n") && strings.Count(text, "\n") != strings.Count(text, "\r\n") {
					t.Fatal("mixed line endings")
				}
				var doc struct {
					Hooks map[string][]hookGroup
				}
				if err := json.Unmarshal([]byte(strings.TrimPrefix(text, byteOrderMark)), &doc); err != nil {
					t.Fatal(err)
				}
				want, _ := ep.hook("codex")
				for _, event := range events {
					groups := doc.Hooks[event.name]
					if len(groups) == 0 || !reflect.DeepEqual(groups[len(groups)-1], hookGroup{event.matcher, []hookHandler{want}}) {
						t.Fatal(event.name, groups)
					}
				}
			}
			if state := Configure(t.Context(), client, ep, none); state != "configured" {
				t.Fatal(state)
			}
			check()
			previous := ep
			ep.FolderID = strings.Repeat("b", 32) + "-files"
			if state := Configure(t.Context(), client, ep, previous); state != "configured" {
				t.Fatal(state)
			}
			check()
			if err := Remove(t.Context(), client, ep); err != nil {
				t.Fatal(err)
			}
			if got := string(read(t, file)); got != original {
				t.Fatalf("removal left\n%s", got)
			}
		})
	}
}

// The settings that v1.0.13 wrote lack Claude Code's PowerShell tool.
func TestEarlierClaudeSetupSeesPowerShellEdits(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("SYNCWORKING_FIXTURE_CLAUDE", "1")
	ep := endpoint(t)
	client := agentworker.Installation{Name: "claude", Path: ep.Program}
	file := filepath.Join(ep.Folder, ".claude", "settings.local.json")
	if state := Configure(t.Context(), client, ep, none); state != "configured" {
		t.Fatal(state)
	}
	current := string(read(t, file))
	earlier := strings.Replace(current, quoted(toolMatcher(agentapi.EditTools)), quoted(oldEditMatcher), 1)
	narrow := strings.Replace(current, quoted(toolMatcher(agentapi.EditTools)), quoted("^Write$"), 1)
	if earlier == current {
		t.Fatal("no list of edit tools in", current)
	}
	for _, test := range []struct{ name, before, after string }{
		{"generated list", earlier, current},
		{"chosen by the person", narrow, narrow},
	} {
		write(t, file, test.before)
		if state := Configure(t.Context(), client, ep, ep); state != "configured" || string(read(t, file)) != test.after {
			t.Fatal(test.name, state, string(read(t, file)))
		}
	}
}

func TestRemoveLeavesOtherSettings(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("SYNCWORKING_FIXTURE_CLAUDE", "1")
	for _, name := range []string{"codex", "claude"} {
		t.Run(name, func(t *testing.T) {
			ep := endpoint(t)
			client := agentworker.Installation{Name: name, Path: ep.Program}
			dir := filepath.Join(ep.Folder, "."+name)
			setUp := func() {
				t.Helper()
				if state := Configure(t.Context(), client, ep, ep); state != "configured" {
					t.Fatal(state)
				}
			}
			registered := func() bool {
				doc, err := readClaudeConfig(claudeConfigFile())
				if err != nil {
					t.Fatal(err)
				}
				_, found, _ := doc.local(ep)
				return found
			}
			setUp()
			if registered() != (name == "claude") {
				t.Fatal("the registration does not match the client")
			}
			if err := Remove(t.Context(), client, ep); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || registered() {
				t.Fatal("left generated settings behind", err)
			}
			if err := Remove(t.Context(), client, ep); err != nil {
				t.Fatal("the second removal", err)
			}
			// A changed command belongs to the person from then on.
			setUp()
			file := filepath.Join(dir, map[string]string{"codex": "hooks.json", "claude": "settings.local.json"}[name])
			hook, _ := ep.hook(name)
			write(t, file, strings.Replace(string(read(t, file)), quoted(hook.Message), quoted("mine"), 1))
			text := strings.Replace(string(read(t, file)), quoted(hook.Command), quoted(hook.Command+"x"), 1)
			write(t, file, strings.Replace(text, quoted("mine"), quoted(hook.Message), 1))
			if err := Remove(t.Context(), client, ep); !errors.Is(err, ErrKept) || registered() {
				t.Fatal(err)
			}
			if text := string(read(t, file)); strings.Count(text, hook.Message) != 1 {
				t.Fatal("kept more than the changed hook", text)
			}
		})
	}
}

// The setup counts entries in the other settings of a client, so the removal
// must not pass over them in silence.
func TestRemoveTellsAboutEntriesElsewhere(t *testing.T) {
	t.Setenv("SYNCWORKING_FIXTURE_CLAUDE", "1")
	server := func(ep Endpoint) string {
		return `{"mcpServers":{"syncworking":{"command":` + quoted(ep.Program) + `,"args":` + quoted(ep.args("-claude-project")) + `}}}`
	}
	for _, test := range []struct {
		client, place, name string
		text                func(Endpoint) string
	}{
		{"codex", "", ".codex/config.toml", func(ep Endpoint) string {
			hook, _ := ep.hook("codex")
			return "[[hooks.Stop]]\n[[hooks.Stop.hooks]]\ntype = \"command\"\ncommand = " + quoted(hook.Command) + "\n"
		}},
		{"claude", "", ".claude/settings.json", func(ep Endpoint) string {
			hook, _ := ep.hook("claude")
			return `{"hooks":{"Stop":[{"hooks":[` + quoted(hook) + `]}]}}`
		}},
		{"claude", "", ".mcp.json", server},
		{"claude", t.TempDir(), ".claude.json", server},
	} {
		t.Run(test.client+" "+test.name, func(t *testing.T) {
			ep := endpoint(t)
			private := test.place
			if private == "" {
				private, test.place = t.TempDir(), ep.Folder
			}
			t.Setenv("CLAUDE_CONFIG_DIR", private)
			file := filepath.Join(test.place, test.name)
			write(t, file, test.text(ep))
			client := agentworker.Installation{Name: test.client, Path: ep.Program}
			if state := Configure(t.Context(), client, ep, none); state != "configured" {
				t.Fatal(state)
			}
			if err := Remove(t.Context(), client, ep); !errors.Is(err, ErrKept) || string(read(t, file)) != test.text(ep) {
				t.Fatalf("%v\n%s", err, read(t, file))
			}
		})
	}
}

// The address is reserved for examples. In one piece, the privacy check of a pull
// request would take the path for one of a real network.
const programOnAServer = `\\192.0.2.1` + `\tools\syncworking.exe`

// An entry in .mcp.json is meant for everybody who works in the folder. It neither
// counts as the connection of this PC nor keeps it from setting up its own.
func TestSharedConnectionNeedsARegistration(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("SYNCWORKING_FIXTURE_CLAUDE", "1")
	for _, server := range []string{
		`{"command":"syncworking","args":["mcp"]}`,
		`{"command":"other","args":[]}`,
	} {
		for _, everywhere := range []string{"none", "this app", "another app"} {
			ep := endpoint(t)
			write(t, filepath.Join(ep.Folder, ".mcp.json"), `{"mcpServers":{"syncworking":`+server+`}}`)
			write(t, claudeConfigFile(), map[string]string{
				"none":        "{}",
				"this app":    `{"mcpServers":{"syncworking":` + quoted(ep.server("claude")) + `}}`,
				"another app": `{"mcpServers":{"syncworking":{"command":"other","args":[]}}}`,
			}[everywhere])
			// A person has to look at an entry of their own for another program.
			own, expected := everywhere == "another app", "configured"
			if own {
				expected = "conflict"
			}
			if state := Configure(t.Context(), agentworker.Installation{Name: "claude", Path: ep.Program}, ep, none); state != expected {
				t.Fatal(server, everywhere, state)
			}
			doc, err := readClaudeConfig(claudeConfigFile())
			if err != nil {
				t.Fatal(err)
			}
			if registered, found, err := doc.local(ep); err != nil || found == own || found && !ep.wrote(registered) {
				t.Fatal(server, everywhere, "registered for the folder:", found, registered, err)
			}
		}
	}
}

// Windows would sign the user in to a server that a settings file names.
func TestCommandOnAServerIsNotLookedUp(t *testing.T) {
	ep, begin := endpoint(t), time.Now()
	if ep.isProgram(programOnAServer) || ep.isProgram(strings.ReplaceAll(programOnAServer, `\`, "/")) || time.Since(begin) > 4*time.Second {
		t.Fatal("looked for the command for", time.Since(begin))
	}
	ep.Program = programOnAServer // The app itself can be there.
	if !ep.isProgram(ep.Program) {
		t.Fatal("does not know its own program")
	}
}

func TestRemoveReportsAMissingClaudeCLI(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("SYNCWORKING_FIXTURE_CLAUDE", "1")
	ep := endpoint(t)
	if state := Configure(t.Context(), agentworker.Installation{Name: "claude", Path: ep.Program}, ep, none); state != "configured" {
		t.Fatal(state)
	}
	if err := Remove(t.Context(), agentworker.Installation{Name: "claude"}, ep); err != ErrRegistered { // The window translates this exact text.
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ep.Folder, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept the hooks", err)
	}
}

// Claude Code keeps one entry per spelling of a folder.
func TestClaudeRegistrationIsFoundUnderAnySpelling(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("folder names differ by case here")
	}
	ep := endpoint(t)
	other := strings.ToUpper(filepath.ToSlash(ep.Folder))
	entry := quoted(ep.server("claude"))
	for _, projects := range []string{
		quoted(filepath.ToSlash(ep.Folder)) + `:{},` + quoted(other) + `:{"mcpServers":{"syncworking":` + entry + `}}`,
		quoted(filepath.ToSlash(ep.Folder)) + `:{"mcpServers":{"syncworking":` + entry + `}},` + quoted(other) + `:{"mcpServers":{"syncworking":{"command":"other"}}}`,
	} {
		var doc claudeConfig
		if err := json.Unmarshal([]byte(`{"projects":{`+projects+`}}`), &doc); err != nil {
			t.Fatal(err)
		}
		for range 20 {
			if s, found, err := doc.local(ep); err != nil || !found || !ep.wrote(s) {
				t.Fatal("missed the registration", s, found, err)
			}
		}
	}
}

// Codex settings name the folder, so they need the new place after a move. The
// setup recognizes its own lines even if it no longer knows the former place.
func TestMovedFolderKeepsItsCodexSetup(t *testing.T) {
	client := agentworker.Installation{Name: "codex"}
	const option = "tool_timeout_sec = 600\n"
	for _, known := range []bool{true, false} {
		ep := endpoint(t)
		previous := ep
		config := func() string { return filepath.Join(ep.Folder, ".codex", "config.toml") }
		if state := Configure(t.Context(), client, ep, none); state != "configured" {
			t.Fatal(state)
		}
		write(t, config(), strings.Replace(string(read(t, config())), blockEnd, option+blockEnd, 1))
		move := func(name string) {
			t.Helper()
			former := ep.Folder
			ep.Folder = filepath.Join(t.TempDir(), name)
			if err := os.CopyFS(ep.Folder, os.DirFS(former)); err != nil {
				t.Fatal(err)
			}
		}
		move("moved")
		if !known {
			previous = none
		}
		if state := Configure(t.Context(), client, ep, previous); state != "configured" {
			t.Fatal(state)
		}
		if got, want := string(read(t, config())), codexServer(ep, "\n")+option+blockEnd+"\n"; got != want {
			t.Fatalf("got\n%s\nwant\n%s", got, want)
		}
		write(t, config(), strings.Replace(string(read(t, config())), option, "", 1))
		move("disconnected before the next renewal")
		if err := Remove(t.Context(), client, ep); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(ep.Folder, ".codex")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("left generated settings behind", err)
		}
	}
}

// TOML counts what follows the generated lines to the same server. Without them
// it would belong to the table in front, or break the file.
func TestRemoveNeverMovesOptions(t *testing.T) {
	client := agentworker.Installation{Name: "codex"}
	for _, original := range []string{"", "[features]\nhooks = true\n", "[mcp_servers.other]\ncommand = \"other\"\ntool_timeout_sec = 30\n"} {
		for _, added := range []string{"", "\n# Mine\n[projects]\n", "tool_timeout_sec = 600\n", "\n[mcp_servers.syncworking.tools.start_task]\napproval_mode = \"approve\"\n"} {
			ep := endpoint(t)
			file := filepath.Join(ep.Folder, ".codex", "config.toml")
			if original != "" {
				write(t, file, original)
			}
			connect := func() {
				t.Helper()
				if state := Configure(t.Context(), client, ep, ep); state != "configured" {
					t.Fatalf("%s after %q", state, original+added)
				}
			}
			connect()
			want, own := original+added, strings.Contains(added, "[projects]")
			write(t, file, string(read(t, file))+added)
			if added != "" && !own {
				want = string(read(t, file))
			}
			connect()
			if err := Remove(t.Context(), client, ep); (err == nil) != (added == "" || own) || err != nil && !errors.Is(err, ErrKept) {
				t.Fatalf("%v after %q", err, original+added)
			}
			if got, _ := os.ReadFile(file); string(got) != want {
				t.Fatalf("got\n%s\nwant\n%s", got, want)
			}
			connect()
		}
	}
}

func TestInlineHooksAreNotDuplicated(t *testing.T) {
	ep := endpoint(t)
	ep.StateDir = ""
	dir := filepath.Join(ep.Folder, ".codex")
	write(t, filepath.Join(dir, "config.toml"), `[[hooks.Stop]]
[[hooks.Stop.hooks]]
type = "command"
command = "Syncworking mcp -task-hook codex"
`)
	if state := Configure(t.Context(), agentworker.Installation{Name: "codex"}, ep, none); state != "configured" {
		t.Fatal(state)
	}
	if bytes.Contains(read(t, filepath.Join(dir, "hooks.json")), []byte(`"Stop"`)) {
		t.Fatal("duplicated inline Stop hook")
	}
}

func TestNativeCodexReadsGeneratedServer(t *testing.T) {
	exe := os.Getenv("SYNCWORKING_TEST_CODEX")
	if exe == "" {
		t.Skip("set SYNCWORKING_TEST_CODEX to the native CLI")
	}
	ep := endpoint(t)
	if state := Configure(t.Context(), agentworker.Installation{Name: "codex"}, ep, none); state != "configured" {
		t.Fatal(state)
	}
	// Read the generated file as a disposable CLI profile to exercise the
	// actual parser without granting workspace or hook trust to a fixture.
	cmd := exec.CommandContext(t.Context(), exe, "mcp", "get", "--json", "syncworking")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "CODEX_HOME="+filepath.Join(ep.Folder, ".codex"))
	result, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Transport struct {
			Command, CWD string
			Args         []string
		}
	}
	if err = json.Unmarshal(result, &config); err != nil {
		t.Fatal(err)
	}
	expected := ep.server("codex")
	if config.Transport.Command != expected.Command || !samePath(config.Transport.CWD, ep.Folder) || !reflect.DeepEqual(config.Transport.Args, expected.Args) {
		t.Fatal("native CLI did not load the generated launch arguments")
	}
}

func TestExistingConflictsAndOptOutRemainIntact(t *testing.T) {
	for _, test := range []struct{ name, config, hooks, want string }{
		{"invalid TOML", "[", "", "conflict"},
		{"name collision", "[mcp_servers.syncworking]\ncommand='other'\n", "", "conflict"},
		{"disabled MCP", "[mcp_servers.syncworking]\nenabled=false\n", "", "disabled"},
		{"disabled hooks", "[features]\nhooks=false\n", "", "disabled"},
		{"invalid hooks", "# original\n", "{broken", "conflict"},
		{"customized hook", "# original\n", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"custom command","statusMessage":"Syncworking task reporting"}]}]}}`, "conflict"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ep := endpoint(t)
			dir := filepath.Join(ep.Folder, ".codex")
			write(t, filepath.Join(dir, "config.toml"), test.config)
			if test.hooks != "" {
				write(t, filepath.Join(dir, "hooks.json"), test.hooks)
			}
			if got := Configure(t.Context(), agentworker.Installation{Name: "codex"}, ep, none); got != test.want {
				t.Fatalf("got %s, want %s", got, test.want)
			}
			if string(read(t, filepath.Join(dir, "config.toml"))) != test.config {
				t.Fatal("changed existing TOML on conflict")
			}
			if test.hooks != "" && string(read(t, filepath.Join(dir, "hooks.json"))) != test.hooks {
				t.Fatal("changed existing hooks on conflict")
			}
		})
	}
}

func TestClaudeHonorsExistingScopeAndDisabledSettings(t *testing.T) {
	ep := endpoint(t)
	private := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", private)
	cli := agentworker.Installation{Name: "claude"}
	local := filepath.Join(ep.Folder, ".claude", "settings.local.json")
	write(t, filepath.Join(private, ".claude.json"), `{"mcpServers":{"syncworking":{"command":"other","args":[]}}}`)
	if got := Configure(t.Context(), cli, ep, none); got != "conflict" {
		t.Fatal(got)
	}
	write(t, local, `{"disabledMcpServers":["syncworking"]}`)
	if got := Configure(t.Context(), cli, ep, none); got != "disabled" {
		t.Fatal(got)
	}
	dir := filepath.Join(t.TempDir(), "repo")
	write(t, filepath.Join(dir, ".git", "HEAD"), "")
	sub := filepath.Join(dir, "part")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	ep.Folder = sub
	if got := Configure(t.Context(), cli, ep, none); got != "claude-project-root" {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(sub, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created settings in a wider Git scope", err)
	}
}

func TestNativeClaudeLocalRegistration(t *testing.T) {
	exe := os.Getenv("SYNCWORKING_TEST_CLAUDE")
	if exe == "" {
		t.Skip("set SYNCWORKING_TEST_CLAUDE to an installed native CLI")
	}
	ep := endpoint(t)
	ep.Folder = filepath.Join(ep.Folder, "work & 자료")
	if err := os.Mkdir(ep.Folder, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	cli := agentworker.Installation{Name: "claude", Path: exe}
	run := func(previous Endpoint) {
		t.Helper()
		if err := configure(t.Context(), cli, ep, previous, []string{ep.Folder}); err != nil {
			t.Fatal(err)
		}
	}
	run(none)
	docConfig, err := readClaudeConfig(claudeConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	saved, ok, err := docConfig.local(ep)
	if err != nil || !ok || !ep.wrote(saved) {
		t.Fatal("missing native local binding", err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Handlers []struct {
				Command string
				Args    []string
			} `json:"hooks"`
		} `json:"hooks"`
	}
	hooks := read(t, filepath.Join(ep.Folder, ".claude", "settings.local.json"))
	if err = json.Unmarshal(hooks, &doc); err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		rows := doc.Hooks[event.name]
		if len(rows) != 1 || len(rows[0].Handlers) != 1 {
			t.Fatal(event.name)
		}
		h := rows[0].Handlers[0]
		if h.Command != ep.Program || !reflect.DeepEqual(h.Args, append(ep.args(), "-folder-id", ep.FolderID, "-task-hook", "claude")) {
			t.Fatal("invalid exec-form hook", event.name)
		}
	}
	file := read(t, claudeConfigFile())
	run(none)
	if !bytes.Equal(file, read(t, claudeConfigFile())) {
		t.Fatal("rewrote existing CLI registration")
	}
	previous := ep
	ep.FolderID = strings.Repeat("b", 32) + "-next"
	run(previous)
	docConfig, err = readClaudeConfig(claudeConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	saved, ok, err = docConfig.local(ep)
	if err != nil || !ok || !ep.wrote(saved) {
		t.Fatal("did not update generated registration", err)
	}
	if err := Remove(t.Context(), cli, ep); err != nil {
		t.Fatal(err)
	}
}
