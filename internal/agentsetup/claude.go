package agentsetup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Only decode the named MCP entry. Claude Code owns its config file and
// performs every mutation through its documented local-scope CLI.
type claudeScope struct {
	Servers struct {
		Syncworking json.RawMessage `json:"syncworking"`
	} `json:"mcpServers"`
	Disabled []string `json:"disabledMcpServers"`
}

func (c claudeScope) lookup() (server, bool, error) {
	raw := c.Servers.Syncworking
	ok := len(raw) > 0
	var s server
	if slices.Contains(c.Disabled, "syncworking") {
		return s, ok, errDisabled
	}
	if ok && json.Unmarshal(raw, &s) != nil {
		return s, true, ErrConflict
	}
	if ok {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return s, true, ErrConflict
		}
		for k, v := range fields {
			if k != "type" && k != "command" && k != "args" && (k != "env" || string(v) != "{}") {
				s.custom = true
			}
		}
	}
	return s, ok, nil
}

func claudeConfigFile() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude.json")
}

type claudeConfig struct {
	claudeScope
	Projects map[string]claudeScope `json:"projects"`
}

// The CLI writes its per-user registration and backups in this directory.
// Check every registered share, including aliases and a not-yet-created file.
func privateClaudeConfig(file string, shares []string) bool {
	physical, err := projects.ResolveFolderPath(filepath.Dir(file))
	if err != nil {
		return false
	}
	for _, share := range shares {
		if share == "" {
			continue
		}
		root, err := projects.ResolveFolderPath(share)
		if err != nil || projects.ContainsPath(share, file) || projects.ContainsPath(root, filepath.Join(physical, filepath.Base(file))) {
			return false
		}
	}
	info, err := os.Lstat(file)
	return errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode().IsRegular()
}

func readClaudeConfig(file string) (claudeConfig, error) {
	var doc claudeConfig
	if !filepath.IsAbs(file) {
		return doc, ErrConflict
	}
	data, err := atomicfile.ReadRegular(file, 16<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return doc, err
	}
	if err = json.Unmarshal(data, &doc); err != nil {
		return doc, ErrConflict
	}
	return doc, nil
}

func (doc claudeConfig) local(folder string) (server, bool, error) {
	for path, scope := range doc.Projects {
		if samePath(filepath.FromSlash(path), folder) {
			return scope.lookup()
		}
	}
	return server{}, false, nil
}

func runClaude(ctx context.Context, exe, folder string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, append([]string{"--setting-sources", "user", "--settings", `{"disableAllHooks":true}`}, args...)...)
	cmd.Dir = folder
	process.HideWindow(cmd)
	// The operation needs no prompt, login flow or model invocation.
	return cmd.Run()
}

func configureClaude(ctx context.Context, root, dir *os.Root, folder, cli, privateFile string, ep Endpoint, previous *Endpoint, shares []string) error {
	hooks, err := readConfig(dir, "settings.local.json")
	if err != nil {
		return err
	}
	// Shared hooks also apply in this project. A manual setup can already
	// supply some or all of the four events.
	shared, err := readConfig(dir, "settings.json")
	if err != nil {
		return err
	}
	var settings struct {
		Hooks       map[string]any `json:"hooks"`
		Disabled    bool           `json:"disableAllHooks"`
		DisabledMCP []string       `json:"disabledMcpServers"`
	}
	if len(shared.data) > 0 && json.Unmarshal(shared.data, &settings) != nil {
		return ErrConflict
	}
	if settings.Disabled || slices.Contains(settings.DisabledMCP, "syncworking") {
		return errDisabled
	}
	want, err := ep.handler("claude")
	if err != nil {
		return err
	}
	var old map[string]any
	if previous != nil {
		old, _ = previous.handler("claude")
	}
	next, err := mergedHooks(hooks.data, settings.Hooks, want, old, "claude")
	if err != nil {
		return err
	}
	expected := ep.server("claude", folder)
	doc, err := readClaudeConfig(privateFile)
	if err != nil {
		return err
	}
	existing, found, err := doc.local(folder)
	if err != nil {
		return err
	}
	if !found {
		project, err := readConfig(root, ".mcp.json")
		if err != nil {
			return err
		}
		var scope claudeScope
		if len(project.data) > 0 && json.Unmarshal(project.data, &scope) != nil {
			return ErrConflict
		}
		existing, found, err = scope.lookup()
		if err != nil {
			return err
		}
		if !found {
			existing, found, err = doc.claudeScope.lookup()
			if err != nil {
				return err
			}
		}
		if found && !existing.compatible(expected) {
			return ErrConflict
		}
	}
	if found && !existing.compatible(expected) {
		if previous == nil || !sameGenerated(existing, previous.server("claude", folder)) {
			return ErrConflict
		}
		if err = runClaude(ctx, cli, folder, "mcp", "remove", "--scope", "local", "syncworking"); err != nil {
			return ErrConflict
		}
		found = false
	}
	if !found {
		err = runClaude(ctx, cli, folder, "mcp", "add-json", "--scope", "local", "syncworking", quoted(expected))
		// Some versions report a local write error without a failing exit
		// code. A retry may also find the same registration already present.
		doc, readErr := readClaudeConfig(privateFile)
		if readErr != nil {
			return readErr
		}
		saved, ok, readErr := doc.local(folder)
		if readErr != nil {
			return readErr
		}
		if !ok || !saved.compatible(expected) {
			if err != nil {
				return err
			}
			return ErrConflict
		}
	}
	return saveConfigs(ctx, dir, shares, configUpdate{hooks, next})
}

func sameGenerated(a, b server) bool {
	return !a.custom && a.compatible(b) && len(a.Args) == len(b.Args)
}

var errClaudeRoot = errors.New("Claude Code would use another Git checkout as its project")

// Claude keys local MCP servers by the main checkout. A subdirectory or
// linked worktree must never silently register its tools for the parent.
func checkClaudeRoot(folder string) error {
	for dir := folder; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			if !samePath(dir, folder) || !info.IsDir() {
				return errClaudeRoot
			}
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if filepath.Dir(dir) == dir {
			return nil
		}
	}
}
