//go:build !windows

package desktop

import (
	"context"
	"os/exec"
)

func testCodexHookCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}
