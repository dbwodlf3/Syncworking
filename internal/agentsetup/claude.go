package agentsetup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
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
	if ok {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &s) != nil || json.Unmarshal(raw, &fields) != nil {
			return s, true, ErrConflict
		}
		for k, v := range fields {
			if k != "type" && k != "command" && k != "args" && (k != "env" || string(v) != "{}") {
				s.custom = true
			}
		}
	}
	if slices.Contains(c.Disabled, "syncworking") {
		return s, ok, errDisabled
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

// local returns the registration of the folder. The file can hold the folder
// under several spellings, such as another case of the drive letter.
func (doc claudeConfig) local(ep Endpoint) (server, bool, error) {
	var result server
	found := false
	for _, path := range slices.Sorted(maps.Keys(doc.Projects)) {
		if !samePath(filepath.FromSlash(path), ep.Folder) {
			continue
		}
		s, ok, err := doc.Projects[path].lookup()
		if err != nil {
			return s, ok, err
		}
		if ok && (!found || ep.serves(s)) {
			result, found = s, true
		}
	}
	return result, found, nil
}

// sharedServer returns the server of the folder's .mcp.json, which is meant for
// everybody who works there.
func sharedServer(folder *os.Root) (server, bool, error) {
	project, err := readConfig(folder, ".mcp.json")
	if err != nil {
		return server{}, false, err
	}
	var scope claudeScope
	if len(project.data) > 0 && json.Unmarshal(project.data, &scope) != nil {
		return server{}, false, ErrConflict
	}
	return scope.lookup()
}

// general returns the server that a folder without a registration of its own
// uses: the one of its .mcp.json or the one for all folders.
func (doc claudeConfig) general(folder *os.Root) (server, bool, error) {
	if s, ok, err := sharedServer(folder); ok || err != nil {
		return s, ok, err
	}
	return doc.claudeScope.lookup()
}

// sharedHooks returns the hooks of the settings that a folder can share. They
// apply here too, and a manual setup can already supply some or all of the four
// events.
func sharedHooks(dir *settings) (map[string]any, error) {
	shared, err := dir.read("settings.json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Hooks       map[string]any `json:"hooks"`
		Disabled    bool           `json:"disableAllHooks"`
		DisabledMCP []string       `json:"disabledMcpServers"`
	}
	if len(shared.data) > 0 && json.Unmarshal(shared.data, &doc) != nil {
		return nil, ErrConflict
	}
	if doc.Disabled || slices.Contains(doc.DisabledMCP, "syncworking") {
		return doc.Hooks, errDisabled
	}
	return doc.Hooks, nil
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

var claudeFiles = []string{"settings.local.json"}

func configureClaude(ctx context.Context, dir *settings, cli, privateFile string, ep, previous Endpoint, shares []string) error {
	previous.Folder = ep.Folder // Claude Code keeps the registration of a moved folder at its old place.
	hooks, err := dir.read("settings.local.json")
	if err != nil {
		return err
	}
	shared, err := sharedHooks(dir)
	if err != nil {
		return err
	}
	next, err := mergedHooks(hooks.data, shared, ep, previous, "claude")
	if err != nil {
		return err
	}
	doc, err := readClaudeConfig(privateFile)
	if err != nil {
		return err
	}
	existing, local, err := doc.local(ep)
	if err != nil {
		return err
	}
	found := local
	if !found {
		if existing, found, err = doc.claudeScope.lookup(); err != nil {
			return err
		}
	}
	outdated := found && !ep.serves(existing)
	if outdated && !(local && previous.wrote(existing)) {
		return ErrConflict
	}
	hookUpdate := update{hooks, next}
	if err := dir.checkGit(ctx, shares, hookUpdate); err != nil {
		return err
	}
	if outdated {
		if err := unregisterClaude(ctx, cli, privateFile, previous); err != nil {
			return ErrConflict
		}
	}
	// Claude Code prefers .mcp.json to a registration for all folders, but not to
	// one for this folder.
	_, shadowed, err := sharedServer(dir.folder)
	if outdated || !local && (!found || shadowed || err != nil) {
		if err := registerClaude(ctx, cli, privateFile, ep); err != nil {
			return err
		}
	}
	return dir.save(claudeFiles, hookUpdate)
}

func registerClaude(ctx context.Context, cli, privateFile string, ep Endpoint) error {
	failed := runClaude(ctx, cli, ep.Folder, "mcp", "add-json", "--scope", "local", "syncworking", quoted(ep.server("claude")))
	// Some versions report a local write error without a failing exit
	// code. A retry may also find the same registration already present.
	doc, err := readClaudeConfig(privateFile)
	if err != nil {
		return err
	}
	saved, ok, err := doc.local(ep)
	if err != nil {
		return err
	}
	if ok && ep.serves(saved) {
		return nil
	}
	if failed != nil {
		return failed
	}
	return ErrConflict
}

func unregisterClaude(ctx context.Context, cli, privateFile string, ep Endpoint) error {
	_ = runClaude(ctx, cli, ep.Folder, "mcp", "remove", "--scope", "local", "syncworking")
	doc, err := readClaudeConfig(privateFile) // It shows whether the entry is gone.
	if err != nil {
		return err
	}
	if saved, ok, _ := doc.local(ep); !ok || !ep.wrote(saved) {
		return nil
	}
	return ErrRegistered
}

func removeClaude(ctx context.Context, dir *settings, cli, privateFile string, ep Endpoint) error {
	hooks, err := dir.read("settings.local.json")
	if err != nil {
		return err
	}
	shared, _ := sharedHooks(dir)
	next, kept := withoutHooks(hooks.data, ep, "claude")
	if err := dir.withdraw(update{hooks, next}); err != nil {
		return err
	}
	doc, err := readClaudeConfig(privateFile)
	if err != nil {
		return err
	}
	existing, local, _ := doc.local(ep)
	if local && ep.wrote(existing) {
		if err := unregisterClaude(ctx, cli, privateFile, ep); err != nil {
			return err
		}
		local = false
	}
	_, general, _ := doc.general(dir.folder)
	if kept || local || general || reportsTasks(shared) {
		return ErrKept
	}
	return nil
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
