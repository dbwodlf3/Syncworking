package desktop

import (
	"context"
	"os/exec"
)

// Codex runs its hooks like this on Windows.
func testCodexHookCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-Command", command)
}
