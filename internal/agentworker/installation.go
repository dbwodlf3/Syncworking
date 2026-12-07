package agentworker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
)

type Installation struct {
	Name string
	Path string
}

// GUI applications and systemd user services often have a shorter PATH than
// the interactive shell. Try native user installs and bundled CLIs as well.
func Installations(folders ...string) []Installation {
	home, _ := os.UserHomeDir()
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/usr/local/bin")
	}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/Applications/Codex.app/Contents/Resources", filepath.Join(home, "Applications/Codex.app/Contents/Resources"))
	}
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			dirs = append(dirs, filepath.Join(local, "Microsoft", "WindowsApps"))
		}
		if roaming := os.Getenv("APPDATA"); roaming != "" {
			dirs = append(dirs, filepath.Join(roaming, "npm"))
		}
	}
	var result []Installation
	for _, name := range []string{"codex", "claude"} {
		if client, ok := findInstallation(name, dirs, folders); ok {
			result = append(result, client)
		}
	}
	return result
}

func findInstallation(name string, dirs, folders []string) (Installation, bool) {
	candidate := func(path string) (Installation, bool) {
		if !filepath.IsAbs(path) {
			return Installation{}, false
		}
		_, err := exec.LookPath(path)
		resolved, ok := process.LocalExecutable(path, folders)
		return Installation{name, resolved}, err == nil && ok
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, path := range nativeCandidates(dir, name) {
			if found, ok := candidate(path); ok {
				return found, true
			}
		}
	}
	if name == "codex" {
		return candidate(bundledCodex())
	}
	return Installation{}, false
}

// Status commands report authentication through their exit status. Discard
// output, which may include an account name. Never launch an interactive login.
func (i Installation) Login(ctx context.Context, localDir string) string {
	args := []string{"login", "status"}
	if i.Name == "claude" {
		args = []string{"auth", "status"}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, i.Path, args...)
	cmd.Dir = localDir
	process.HideWindow(cmd)
	err := cmd.Run()
	if err == nil {
		return "signed-in"
	}
	var exit *exec.ExitError
	if ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "signed-out"
	}
	return "unavailable"
}

// A shared project must not supply the agent executable that probes a login.
func (i Installation) Outside(folders []string) bool {
	_, ok := process.LocalExecutable(i.Path, folders)
	return ok
}
