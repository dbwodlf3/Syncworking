package agentsetup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// Endpoint contains local launch information only. Credentials stay in the
// instance's state directory and are loaded by its MCP process.
type Endpoint struct {
	Program  string
	StateDir string // Empty for the usual directory.
	FolderID string
	Folder   string
}

func (ep Endpoint) args(options ...string) []string {
	args := []string{"mcp"}
	if ep.StateDir != "" {
		args = append(args, "-state-dir", ep.StateDir)
	}
	return append(args, options...)
}

// launches reports whether a command runs this app for this folder. An entry
// written by hand may name the program without its path, leave out the folder
// ID or set a port.
func (ep Endpoint) launches(command string, args []string, hook string) bool {
	if len(args) == 0 || args[0] != "mcp" || !ep.isProgram(command) {
		return false
	}
	options, err := agentapi.ParseLaunch(args[1:], io.Discard)
	return err == nil && !options.Manage && options.TaskHook == hook &&
		(options.FolderID == "" || options.FolderID == ep.FolderID) &&
		samePath(stateDirectory(options.StateDir), stateDirectory(ep.StateDir))
}

func stateDirectory(dir string) string {
	if dir == "" {
		dir, _ = agentapi.DefaultState()
	}
	return dir
}

func (ep Endpoint) isProgram(command string) bool {
	if !filepath.IsAbs(command) {
		name := func(program string) string { return strings.TrimSuffix(strings.ToLower(program), ".exe") }
		return name(command) == "syncworking" || name(command) == name(filepath.Base(ep.Program))
	}
	// The command can come from another PC, for example with a cloned repository.
	return samePath(command, ep.Program) || realpath.OnDrive(command) && samePath(resolved(command), resolved(ep.Program))
}

func resolved(path string) string {
	if physical, err := projects.ResolveFolderPath(path); err == nil {
		return physical
	}
	return path
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

type server struct {
	custom  bool
	Command string   `json:"command" toml:"command"`
	Args    []string `json:"args" toml:"args"`
	CWD     string   `json:"cwd,omitempty" toml:"cwd"`
	Enabled *bool    `json:"-" toml:"enabled"`
	Type    string   `json:"type,omitempty" toml:"type"`
	URL     string   `json:"url,omitempty" toml:"url"`
}

func (ep Endpoint) server(client string) server {
	if client == "claude" {
		return server{Command: ep.Program, Args: ep.args("-claude-project", "-folder-id", ep.FolderID), Type: "stdio"}
	}
	return server{Command: ep.Program, Args: ep.args("-folder-id", ep.FolderID), CWD: ep.Folder}
}

// serves reports whether an existing entry already connects this folder.
func (ep Endpoint) serves(s server) bool {
	return s.URL == "" && (s.Type == "" || s.Type == "stdio") && (s.CWD == "" || samePath(s.CWD, ep.Folder)) && ep.launches(s.Command, s.Args, "")
}

// wrote reports whether the setup itself registered an entry with Claude Code.
func (ep Endpoint) wrote(s server) bool {
	want := ep.server("claude")
	return !s.custom && s.Type == want.Type && samePath(s.Command, want.Command) && slices.Equal(s.Args, want.Args)
}

const blockStart = "# Syncworking folder MCP\n"
const blockEnd = "# End Syncworking folder MCP"

func quoted(v any) string { b, _ := json.Marshal(v); return string(b) }

// codexServer returns the generated lines of config.toml with the line endings
// of the file. The comment behind them does not end the table, so options that
// a person adds below it belong to this server too.
func codexServer(ep Endpoint, eol string) string {
	s := ep.server("codex")
	return strings.ReplaceAll(blockStart+strings.Join([]string{
		"[mcp_servers.syncworking]",
		"command = " + quoted(s.Command),
		"args = " + quoted(s.Args),
		"cwd = " + quoted(s.CWD),
		`env_vars = ["APPDATA", "XDG_CONFIG_HOME"]`,
		"",
	}, "\n"), "\n", eol)
}

// writtenServer finds the lines that the setup wrote for one of the endpoints.
// A folder brings them along when it moves, so they can name its former place.
func writtenServer(content, eol string, old server, endpoints ...Endpoint) string {
	for _, ep := range endpoints {
		ep.Folder = old.CWD
		if lines := codexServer(ep, eol); strings.Count(content, lines) == 1 {
			return lines
		}
	}
	return ""
}

func lineEnding(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

type codexDocument struct {
	Servers struct {
		Syncworking *server `toml:"syncworking"`
	} `toml:"mcp_servers"`
	Hooks    map[string]any `toml:"hooks"`
	Features struct {
		Hooks *bool `toml:"hooks"`
	} `toml:"features"`
}

func readCodex(content string) (codexDocument, error) {
	var doc codexDocument
	if _, err := toml.Decode(strings.TrimPrefix(content, byteOrderMark), &doc); err != nil {
		return doc, ErrConflict
	}
	return doc, nil
}

var errDisabled = errors.New("disabled in existing client settings")

func codexConfig(data []byte, ep, previous Endpoint) ([]byte, map[string]any, error) {
	content := string(data)
	doc, err := readCodex(content)
	if err != nil {
		return nil, nil, err
	}
	if doc.Features.Hooks != nil && !*doc.Features.Hooks {
		return nil, nil, errDisabled
	}
	eol := lineEnding(content)
	if old := doc.Servers.Syncworking; old != nil {
		if old.Enabled != nil && !*old.Enabled {
			return nil, nil, errDisabled
		}
		if ep.serves(*old) {
			return data, doc.Hooks, nil
		}
		lines := writtenServer(content, eol, *old, previous, ep)
		if lines == "" {
			return nil, nil, ErrConflict
		}
		content = strings.Replace(content, lines, codexServer(ep, eol), 1)
	} else {
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += eol
		}
		if content != "" {
			content += eol
		}
		content += codexServer(ep, eol) + blockEnd + eol
	}
	// Inline tables can be closed to extension. Keep the original bytes
	// untouched unless the combined TOML actually defines the intended server.
	if check, err := readCodex(content); err != nil || check.Servers.Syncworking == nil || !ep.serves(*check.Servers.Syncworking) {
		return nil, nil, ErrConflict
	}
	return []byte(content), doc.Hooks, nil
}

// withoutCodexServer removes the generated server. It also reports whether an
// entry remains that a person wrote or changed.
func withoutCodexServer(data []byte, ep Endpoint) (left []byte, kept bool) {
	content := string(data)
	doc, err := readCodex(content)
	if err != nil {
		return data, true
	}
	kept = reportsTasks(doc.Hooks)
	if doc.Servers.Syncworking == nil {
		return data, kept
	}
	eol := lineEnding(content)
	lines := writtenServer(content, eol, *doc.Servers.Syncworking, ep)
	if lines == "" {
		return data, true
	}
	before, after, _ := strings.Cut(content, lines)
	if strings.HasSuffix(before, eol+eol) { // The setup put a blank line in front.
		before = strings.TrimSuffix(before, eol)
	}
	rest := before + strings.TrimPrefix(strings.Replace(after, blockEnd, "", 1), eol)
	if !onlyServerRemoved(content, rest) {
		return data, true
	}
	if strings.TrimSpace(strings.TrimPrefix(rest, byteOrderMark)) == "" {
		return nil, kept
	}
	return []byte(rest), kept
}

// onlyServerRemoved reports whether everything else keeps its meaning. Options
// that a person added to the server would move to the table in front of it.
func onlyServerRemoved(content, rest string) bool {
	want, got := make(map[string]any), make(map[string]any)
	if _, err := toml.Decode(strings.TrimPrefix(content, byteOrderMark), &want); err != nil {
		return false
	}
	if _, err := toml.Decode(strings.TrimPrefix(rest, byteOrderMark), &got); err != nil {
		return false
	}
	servers, _ := want["mcp_servers"].(map[string]any)
	delete(servers, "syncworking")
	if len(servers) == 0 && got["mcp_servers"] == nil {
		delete(want, "mcp_servers")
	}
	return reflect.DeepEqual(want, got)
}

var codexFiles = []string{"config.toml", "hooks.json"}

func configureCodex(ctx context.Context, dir *settings, ep, previous Endpoint, shares []string) error {
	config, err := dir.read("config.toml")
	if err != nil {
		return err
	}
	server, inline, err := codexConfig(config.data, ep, previous)
	if err != nil {
		return err
	}
	hooks, err := dir.read("hooks.json")
	if err != nil {
		return err
	}
	handlers, err := mergedHooks(hooks.data, inline, ep, previous, "codex")
	if err != nil {
		return err
	}
	updates := []update{{config, server}, {hooks, handlers}}
	if err := dir.checkGit(ctx, shares, updates...); err != nil {
		return err
	}
	return dir.save(codexFiles, updates...)
}

func removeCodex(dir *settings, ep Endpoint) error {
	config, err := dir.read("config.toml")
	if err != nil {
		return err
	}
	hooks, err := dir.read("hooks.json")
	if err != nil {
		return err
	}
	server, keptServer := withoutCodexServer(config.data, ep)
	handlers, keptHooks := withoutHooks(hooks.data, ep, "codex")
	if err := dir.withdraw(update{config, server}, update{hooks, handlers}); err != nil {
		return err
	}
	if keptServer || keptHooks {
		return ErrKept
	}
	return nil
}
