package agentsetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentworker"
)

func endpoint(t *testing.T) Endpoint {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Endpoint{Program: program, StateDir: t.TempDir(), FolderID: strings.Repeat("a", 32) + "-files"}
}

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
	folder, ep := t.TempDir(), endpoint(t)
	config := filepath.Join(folder, ".codex", "config.toml")
	hooks := filepath.Join(folder, ".codex", "hooks.json")
	const original = "# keep my comment\r\n[features]\r\nhooks = true\r\n[mcp_servers.other]\r\nurl = 'https://example.invalid/mcp'\r\n"
	write(t, config, original)
	write(t, hooks, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"keep-me"}]}]},"keep":9007199254740993}`)
	client := agentworker.Installation{Name: "codex"}
	run := func(prev *Endpoint) {
		t.Helper()
		if state := Configure(t.Context(), folder, client, ep, prev); state != "configured" {
			t.Fatal(state)
		}
	}
	run(nil)
	configured, handlers := read(t, config), read(t, hooks)
	if !bytes.HasPrefix(configured, []byte(original)) || bytes.Count(configured, []byte(blockStart[:len(blockStart)-1])) != 1 ||
		!bytes.Contains(handlers, []byte("keep-me")) || !bytes.Contains(handlers, []byte("9007199254740993")) {
		t.Fatal("existing client settings were lost")
	}
	run(nil)
	if !bytes.Equal(configured, read(t, config)) || !bytes.Equal(handlers, read(t, hooks)) {
		t.Fatal("duplicate or rewritten setup")
	}
	previous := ep
	ep.FolderID = strings.Repeat("b", 32) + "-files"
	run(&previous)
	if bytes.Contains(read(t, config), []byte(previous.FolderID)) || bytes.Contains(read(t, hooks), []byte(previous.FolderID)) {
		t.Fatal("stale registration")
	}
}

func TestTrackedSettingsStayPrivate(t *testing.T) {
	folder, ep := t.TempDir(), endpoint(t)
	name := filepath.Join(folder, ".codex", "config.toml")
	const original = "# Project-owned settings\n"
	write(t, name, original)
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "--force", "--", ".codex/config.toml"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", folder}, args...)...)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	state := Configure(t.Context(), folder, agentworker.Installation{Name: "codex"}, ep, nil)
	if state != "conflict" || string(read(t, name)) != original {
		t.Fatal("automatic setup changed versioned client settings", state)
	}
	if _, err := os.Stat(filepath.Join(folder, ".codex", "hooks.json")); !os.IsNotExist(err) {
		t.Fatal("automatic setup wrote a partial configuration", err)
	}
}

func TestClaudeUserRegistrationOutsideAllShares(t *testing.T) {
	project, other := t.TempDir(), t.TempDir()
	configDir := filepath.Join(other, "client-settings")
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	ep := endpoint(t)
	run := func() string {
		return Configure(t.Context(), project, agentworker.Installation{Name: "claude"}, ep, nil, other)
	}
	if state := run(); state != "conflict" {
		t.Fatal("would create private CLI settings in a different share", state)
	}
	file := filepath.Join(configDir, ".claude.json")
	write(t, file, "{}")
	if state := run(); state != "conflict" || string(read(t, file)) != "{}" {
		t.Fatal("would edit existing private CLI settings in a different share", state)
	}
	if _, err := os.Lstat(filepath.Join(project, ".claude")); !os.IsNotExist(err) {
		t.Fatal("created partial project settings", err)
	}
}

func TestManualAndInlineHooksAreNotDuplicated(t *testing.T) {
	folder, ep := t.TempDir(), endpoint(t)
	dir := filepath.Join(folder, ".codex")
	write(t, filepath.Join(dir, "config.toml"), `[[hooks.Stop]]
[[hooks.Stop.hooks]]
type = "command"
command = "Syncworking mcp -task-hook codex"
`)
	if state := Configure(t.Context(), folder, agentworker.Installation{Name: "codex"}, ep, nil); state != "configured" {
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
	folder, ep := t.TempDir(), endpoint(t)
	if state := Configure(t.Context(), folder, agentworker.Installation{Name: "codex"}, ep, nil); state != "configured" {
		t.Fatal(state)
	}
	// Read the generated file as a disposable CLI profile to exercise the
	// actual parser without granting workspace or hook trust to a fixture.
	cmd := exec.CommandContext(t.Context(), exe, "mcp", "get", "--json", "syncworking")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "CODEX_HOME="+filepath.Join(folder, ".codex"))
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
	expected := ep.server("codex", folder)
	if config.Transport.Command != expected.Command || !samePath(config.Transport.CWD, folder) || !reflect.DeepEqual(config.Transport.Args, expected.Args) {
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
			folder, ep := t.TempDir(), endpoint(t)
			dir := filepath.Join(folder, ".codex")
			write(t, filepath.Join(dir, "config.toml"), test.config)
			if test.hooks != "" {
				write(t, filepath.Join(dir, "hooks.json"), test.hooks)
			}
			if got := Configure(t.Context(), folder, agentworker.Installation{Name: "codex"}, ep, nil); got != test.want {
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
	folder, ep := t.TempDir(), endpoint(t)
	private := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", private)
	cli := agentworker.Installation{Name: "claude"}
	local := filepath.Join(folder, ".claude", "settings.local.json")
	write(t, filepath.Join(private, ".claude.json"), `{"mcpServers":{"syncworking":{"command":"other","args":[]}}}`)
	if got := Configure(t.Context(), folder, cli, ep, nil); got != "conflict" {
		t.Fatal(got)
	}
	write(t, local, `{"disabledMcpServers":["syncworking"]}`)
	if got := Configure(t.Context(), folder, cli, ep, nil); got != "disabled" {
		t.Fatal(got)
	}
	dir := filepath.Join(t.TempDir(), "repo")
	write(t, filepath.Join(dir, ".git", "HEAD"), "")
	sub := filepath.Join(dir, "part")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if got := Configure(t.Context(), sub, cli, ep, nil); got != "claude-project-root" {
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
	folder := filepath.Join(t.TempDir(), "work & 자료")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	cli, ep := agentworker.Installation{Name: "claude", Path: exe}, endpoint(t)
	run := func(prev *Endpoint) {
		t.Helper()
		if err := configure(t.Context(), folder, cli, ep, prev, []string{folder}); err != nil {
			t.Fatal(err)
		}
	}
	run(nil)
	docConfig, err := readClaudeConfig(claudeConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	saved, ok, err := docConfig.local(folder)
	if err != nil || !ok || !sameGenerated(saved, ep.server("claude", folder)) {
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
	hooks := read(t, filepath.Join(folder, ".claude", "settings.local.json"))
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
	run(nil)
	if !bytes.Equal(file, read(t, claudeConfigFile())) {
		t.Fatal("rewrote existing CLI registration")
	}
	previous := ep
	ep.FolderID = strings.Repeat("b", 32) + "-next"
	run(&previous)
	docConfig, err = readClaudeConfig(claudeConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	saved, ok, err = docConfig.local(folder)
	if err != nil || !ok || !sameGenerated(saved, ep.server("claude", folder)) {
		t.Fatal("did not update generated registration", err)
	}
}
