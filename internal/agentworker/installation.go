package agentworker

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
)

type Installation struct {
	Name string
	Path string
	// The desktop app signs in the sessions it starts. Its CLI reports
	// signed-out when another program asks.
	AppLogin bool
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
		resolved, ok := process.LocalFile(path, folders)
		return Installation{Name: name, Path: resolved}, err == nil && ok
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
	for _, path := range bundledClaude() {
		if found, ok := candidate(path); ok {
			found.AppLogin = true
			return found, true
		}
	}
	return Installation{}, false
}

// The Claude desktop app keeps the CLI of its Code sessions in a directory per
// version and leaves it off PATH. The latest download comes first.
func bundledClaude() []string {
	type place struct{ root, programs string }
	var places []place
	switch runtime.GOOS {
	case "windows":
		places = []place{
			{filepath.Join(os.Getenv("LOCALAPPDATA"), "Claude-Data"), "*/claude-code/*/*/claude.exe"}, // Store package
			{filepath.Join(os.Getenv("APPDATA"), "Claude"), "claude-code/*/claude.exe"},
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		places = []place{{filepath.Join(home, "Library", "Application Support", "Claude"), "claude-code/*/claude.app/Contents/MacOS/claude"}}
	}
	var paths []string
	downloaded := make(map[string]time.Time)
	for _, p := range places {
		names, _ := fs.Glob(os.DirFS(p.root), p.programs)
		for _, name := range names {
			path := filepath.Join(p.root, filepath.FromSlash(name))
			if info, err := os.Stat(path); err == nil {
				paths, downloaded[path] = append(paths, path), info.ModTime()
			}
		}
	}
	slices.SortFunc(paths, func(a, b string) int { return downloaded[b].Compare(downloaded[a]) })
	return paths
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
	_, ok := process.LocalFile(i.Path, folders)
	return ok
}
