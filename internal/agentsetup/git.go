package agentsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
)

// A nested .gitignore cannot protect an already tracked settings file.
// Ask the owning checkout about each file before writing local launch paths.
func checkPrivateSettings(ctx context.Context, dir string, shares, rules []string) error {
	for current := dir; ; current = filepath.Dir(current) {
		_, err := os.Lstat(filepath.Join(current, ".git"))
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return ErrConflict
		}
		if filepath.Dir(current) == current {
			return nil
		}
	}
	program, err := exec.LookPath("git")
	program, ok := process.LocalExecutable(program, shares)
	if err != nil || !ok {
		return ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, rule := range rules {
		cmd := exec.CommandContext(ctx, program, "-C", dir, "-c", "core.fsmonitor=false", "check-ignore", "--quiet", "--", strings.TrimPrefix(rule, "/"))
		process.HideWindow(cmd)
		for _, v := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
				cmd.Env = append(cmd.Env, v)
			}
		}
		cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
		if err := cmd.Run(); err != nil {
			return ErrConflict
		}
	}
	return nil
}
