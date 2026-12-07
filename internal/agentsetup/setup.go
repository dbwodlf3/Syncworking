package agentsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

var ErrCommandPath = errors.New("the installed program or state path cannot be quoted by the hook shell")

type Status struct {
	Client string `json:"client"`
	State  string `json:"state"`
	Contact
}

type Contact struct {
	MCP  bool `json:"mcp,omitempty"`
	Hook bool `json:"hook,omitempty"`
}

func Configure(ctx context.Context, folder string, client agentworker.Installation, ep Endpoint, previous *Endpoint, shares ...string) string {
	err := configure(ctx, folder, client, ep, previous, append(shares, folder))
	switch {
	case err == nil:
		return "configured"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, errDisabled):
		return "disabled"
	case errors.Is(err, ErrCommandPath):
		return "command-path"
	case errors.Is(err, errClaudeRoot):
		return "claude-project-root"
	default:
		return "setup-failed"
	}
}

func configure(ctx context.Context, folder string, client agentworker.Installation, ep Endpoint, previous *Endpoint, shares []string) error {
	id, _, _ := strings.Cut(ep.FolderID, "-")
	if !filepath.IsAbs(folder) || !filepath.IsAbs(ep.Program) || !projects.ValidID(id) || !projects.ValidFolderID(id, ep.FolderID) || (client.Name != "codex" && client.Name != "claude") {
		return ErrConflict
	}
	privateFile := claudeConfigFile()
	if client.Name == "claude" {
		if err := checkClaudeRoot(folder); err != nil {
			return err
		}
		if rel, err := filepath.Rel(folder, privateFile); err == nil && filepath.IsLocal(rel) {
			return ErrConflict
		}
	}
	target := filepath.Join(folder, "."+client.Name)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, global := range []string{filepath.Join(home, "."+client.Name), os.Getenv("CODEX_HOME"), os.Getenv("CLAUDE_CONFIG_DIR")} {
		if global == "" {
			continue
		}
		if p, err := filepath.EvalSymlinks(global); err == nil {
			global = p
		}
		if samePath(target, global) {
			return ErrConflict
		}
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := settingsDir(root, "."+client.Name)
	if err != nil {
		return err
	}
	defer dir.Close()
	if client.Name == "codex" {
		return configureCodex(ctx, dir, folder, ep, previous, shares)
	}
	return configureClaude(ctx, root, dir, folder, client.Path, privateFile, ep, previous, shares)
}
