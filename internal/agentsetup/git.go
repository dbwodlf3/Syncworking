package agentsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
)

var (
	errGitUnavailable = errors.New("Git could not check whether the client settings stay out of commits")
	errNotIgnored     = errors.New("Git would commit the client settings of this PC")
)

// checkGit makes sure that the owning checkout leaves the settings alone,
// because they contain launch paths of this PC. An ignore file cannot protect
// a settings file that Git already tracks.
func (s *settings) checkGit(ctx context.Context, shares []string, updates ...update) error {
	folder := s.folder.Name()
	ignore, err := s.read(".gitignore")
	if err != nil {
		return err
	}
	rules := strings.Fields(string(ignore.data))
	var files []string
	private := true // As far as the generated ignore file tells without Git.
	for _, u := range updates {
		if u.changes() {
			files = append(files, s.name+"/"+u.file.name)
			isNew := u.file.info == nil && ignore.info == nil
			private = private && (isNew || slices.Contains(rules, "/"+u.file.name))
		}
	}
	inside, err := inCheckout(folder)
	if err != nil {
		return errGitUnavailable
	}
	if len(files) == 0 || !inside {
		return nil
	}
	program, err := exec.LookPath("git")
	program, ok := process.LocalFile(program, shares)
	if err != nil || !ok {
		if private {
			return nil
		}
		return errGitUnavailable
	}
	// An existing ignore file has to cover all files. Without one the setup adds
	// its own, which covers every file that Git does not track.
	command, want := "check-ignore", len(files)
	if ignore.info == nil {
		command, want = "ls-files", 0
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, append([]string{"-C", folder, "-c", "safe.bareRepository=explicit",
		"-c", "core.fsmonitor=false", command, "--"}, files...)...)
	process.HideWindow(cmd)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	listed, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) { // 1 means that no file is ignored.
		return errGitUnavailable
	}
	if len(strings.Fields(string(listed))) != want {
		return errNotIgnored
	}
	return nil
}

func inCheckout(folder string) (bool, error) {
	for dir := folder; ; dir = filepath.Dir(dir) {
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		if filepath.Dir(dir) == dir {
			return false, nil
		}
	}
}
