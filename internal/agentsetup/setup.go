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

var (
	ErrKept       = errors.New("직접 추가하거나 바꾼 연결 설정은 그대로 두었습니다. 클라이언트 설정에서 syncworking 항목을 확인하세요")
	ErrRegistered = errors.New("Claude Code의 MCP 등록을 지우지 못했습니다. 이 폴더에서 claude mcp remove --scope local syncworking 명령을 실행하세요")
)

type Status struct {
	Client string `json:"client"`
	State  string `json:"state"`
	Contact
}

type Contact struct {
	MCP  bool `json:"mcp,omitempty"`
	Hook bool `json:"hook,omitempty"`
}

// Configure connects a client to a folder and returns the state to show.
// previous is what an earlier call wrote, maybe at a former place of the
// folder. The setup may renew it.
func Configure(ctx context.Context, client agentworker.Installation, ep, previous Endpoint, shares ...string) string {
	err := configure(ctx, client, ep, previous, append(shares, ep.Folder))
	switch {
	case err == nil:
		return "configured"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, errDisabled):
		return "disabled"
	case errors.Is(err, errGitUnavailable):
		return "git-unavailable"
	case errors.Is(err, errNotIgnored):
		return "not-ignored"
	case errors.Is(err, ErrCommandPath):
		return "command-path"
	case errors.Is(err, errClaudeRoot):
		return "claude-project-root"
	default:
		return "setup-failed"
	}
}

func configure(ctx context.Context, client agentworker.Installation, ep, previous Endpoint, shares []string) error {
	id, _, _ := strings.Cut(ep.FolderID, "-")
	if !filepath.IsAbs(ep.Folder) || !filepath.IsAbs(ep.Program) || !projects.ValidID(id) || !projects.ValidFolderID(id, ep.FolderID) || (client.Name != "codex" && client.Name != "claude") {
		return ErrConflict
	}
	privateFile := claudeConfigFile()
	if client.Name == "claude" {
		if err := checkClaudeRoot(ep.Folder); err != nil {
			return err
		}
		if !privateClaudeConfig(privateFile, shares) {
			return ErrConflict
		}
	}
	target := resolved(filepath.Join(ep.Folder, "."+client.Name))
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, global := range []string{filepath.Join(home, "."+client.Name), os.Getenv("CODEX_HOME"), os.Getenv("CLAUDE_CONFIG_DIR")} {
		if global != "" && samePath(target, resolved(global)) {
			return ErrConflict
		}
	}
	dir, err := openSettings(ep.Folder, "."+client.Name)
	if err != nil {
		return err
	}
	defer dir.close()
	if client.Name == "codex" {
		return configureCodex(ctx, dir, ep, previous, shares)
	}
	return configureClaude(ctx, dir, client.Path, privateFile, ep, previous, shares)
}

// Remove withdraws what Configure wrote for ep. Entries that a person added or
// changed stay, which ErrKept reports.
func Remove(ctx context.Context, client agentworker.Installation, ep Endpoint) error {
	dir, err := openSettings(ep.Folder, "."+client.Name)
	if err != nil {
		return err
	}
	defer dir.close()
	if client.Name == "codex" {
		return removeCodex(dir, ep)
	}
	return removeClaude(ctx, dir, client.Path, claudeConfigFile(), ep)
}
