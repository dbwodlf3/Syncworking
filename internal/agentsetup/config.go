package agentsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Endpoint contains local launch information only. Credentials stay in the
// instance's state directory and are loaded by its MCP process.
type Endpoint struct {
	Program  string
	StateDir string
	FolderID string
}

func (ep Endpoint) args() []string {
	args := []string{"mcp"}
	if ep.StateDir != "" {
		args = append(args, "-state-dir", ep.StateDir)
	}
	return args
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

func (ep Endpoint) server(client, folder string) server {
	s := server{Command: ep.Program, Args: ep.args(), CWD: folder}
	if client == "claude" {
		s.CWD = ""
		s.Type = "stdio"
		s.Args = append(s.Args, "-claude-project")
	}
	s.Args = append(s.Args, "-folder-id", ep.FolderID)
	return s
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (s server) compatible(want server) bool {
	if s.URL != "" || (s.Type != "" && s.Type != "stdio") || !samePath(s.Command, want.Command) || (s.CWD != "" && !samePath(s.CWD, want.CWD)) {
		return false
	}
	// Also recognize the manual setup from earlier releases.
	return slices.Equal(s.Args, want.Args) || slices.Equal(s.Args, want.Args[:len(want.Args)-2])
}

const blockStart = "# Syncworking folder MCP\n"
const blockEnd = "# End Syncworking folder MCP\n"

func quoted(v any) string { b, _ := json.Marshal(v); return string(b) }

func codexBlock(s server) string {
	return blockStart + strings.Join([]string{
		"[mcp_servers.syncworking]",
		"command = " + quoted(s.Command),
		"args = " + quoted(s.Args),
		"cwd = " + quoted(s.CWD),
		`env_vars = ["APPDATA", "XDG_CONFIG_HOME"]`,
		"",
	}, "\n") + blockEnd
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

var errDisabled = errors.New("disabled in existing client settings")

func codexConfig(data []byte, want server, previous *server) ([]byte, map[string]any, error) {
	var doc codexDocument
	if _, err := toml.Decode(string(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})), &doc); err != nil {
		return nil, nil, ErrConflict
	}
	if doc.Features.Hooks != nil && !*doc.Features.Hooks {
		return nil, nil, errDisabled
	}
	content := string(data)
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	block := func(s server) string { return strings.ReplaceAll(codexBlock(s), "\n", eol) }
	if old := doc.Servers.Syncworking; old != nil {
		if old.Enabled != nil && !*old.Enabled {
			return nil, nil, errDisabled
		}
		if old.compatible(want) {
			return data, doc.Hooks, nil
		}
		if previous == nil || !old.compatible(*previous) || strings.Count(content, block(*previous)) != 1 {
			return nil, nil, ErrConflict
		}
		content = strings.Replace(content, block(*previous), block(want), 1)
	} else {
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += eol
		}
		if content != "" {
			content += eol
		}
		content += block(want)
	}
	// Inline tables can be closed to extension. Keep the original bytes
	// untouched unless the combined TOML actually defines the intended server.
	var check codexDocument
	if _, err := toml.Decode(strings.TrimPrefix(content, "\uFEFF"), &check); err != nil || check.Servers.Syncworking == nil || !check.Servers.Syncworking.compatible(want) {
		return nil, nil, ErrConflict
	}
	return []byte(content), doc.Hooks, nil
}

func configureCodex(ctx context.Context, dir *os.Root, folder string, ep Endpoint, previous *Endpoint, shares []string) error {
	config, err := readConfig(dir, "config.toml")
	if err != nil {
		return err
	}
	var prevServer *server
	var old map[string]any
	if previous != nil {
		s := previous.server("codex", folder)
		prevServer = &s
		old, _ = previous.handler("codex")
	}
	next, inline, err := codexConfig(config.data, ep.server("codex", folder), prevServer)
	if err != nil {
		return err
	}
	hooks, err := readConfig(dir, "hooks.json")
	if err != nil {
		return err
	}
	want, err := ep.handler("codex")
	if err != nil {
		return err
	}
	inlineJSON, _ := asJSON(inline).(map[string]any)
	hookData, err := mergedHooks(hooks.data, inlineJSON, want, old, "codex")
	if err != nil {
		return err
	}
	return saveConfigs(ctx, dir, shares, configUpdate{config, next}, configUpdate{hooks, hookData})
}
