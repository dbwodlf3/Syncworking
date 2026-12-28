package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// A first transfer of a large project takes long, and a person can cancel it.
const transferLimit = 30 * time.Minute

type Binding struct {
	Path         string
	Remote       string
	LocalBranch  string
	RemoteBranch string
}

type Checkout struct {
	Path    string
	Branch  string
	Remotes []string
}

// ErrNoCheckout means that a folder is not inside a Git working tree.
var ErrNoCheckout = errors.New("Git 작업 폴더를 선택하세요")

// ErrCanceled ends a transfer that a person cancelled.
var ErrCanceled = errors.New("Git 작업을 취소했습니다")

// Client keeps one validated Git executable for all commands in an operation.
type Client struct {
	executable string
}

func Find(sharedPaths []string) (Client, error) {
	path, err := exec.LookPath("git")
	if err != nil {
		return Client{}, errors.New("Git을 설치하고 PATH에서 실행할 수 있게 설정하세요")
	}
	exe, ok := process.LocalFile(path, sharedPaths)
	if !ok {
		return Client{}, errors.New("공유 폴더 밖에 설치된 Git 실행 파일을 사용하세요")
	}
	return Client{executable: exe}, nil
}

func (c Client) Inspect(path string) (Checkout, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.inspect(ctx, path)
}

func (c Client) inspect(ctx context.Context, path string) (Checkout, error) {
	if !filepath.IsAbs(path) || !hasRepository(path) {
		return Checkout{}, ErrNoCheckout
	}
	root, err := c.Output(ctx, path, "rev-parse", "--show-toplevel")
	if err != nil {
		return Checkout{}, err
	}
	root = filepath.FromSlash(root)
	// A checkout has its own .git, which stays on this PC. Git also accepts a
	// directory that holds the files of a repository itself.
	if _, err := os.Lstat(filepath.Join(root, ".git")); err != nil {
		return Checkout{}, ErrNoCheckout
	}
	// --short can return "heads/main" when a tag has the same name.
	ref, err := c.Output(ctx, root, "symbolic-ref", "--quiet", "HEAD")
	branch, local := strings.CutPrefix(ref, "refs/heads/")
	if err != nil || !local {
		return Checkout{}, errors.New("Git 작업 폴더에서 로컬 브랜치를 먼저 선택하세요")
	}
	remotes, err := c.Output(ctx, root, "remote")
	if err != nil {
		return Checkout{}, err
	}
	return Checkout{Path: root, Branch: branch, Remotes: strings.Fields(remotes)}, nil
}

// hasRepository looks for the entry at the root of every checkout. Git's own
// answer for a plain folder is translated text.
func hasRepository(path string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// Output runs Git in a checkout with the app's noninteractive environment.
func (c Client) Output(ctx context.Context, path string, args ...string) (string, error) {
	// Git neither runs a program that a remote names nor starts a file monitor
	// here, and it uses no bare repository.
	cmd := exec.CommandContext(ctx, c.executable, append([]string{"-C", path, "-c", "protocol.ext.allow=never",
		"-c", "safe.bareRepository=explicit", "-c", "core.fsmonitor=false"}, args...)...)
	process.HideWindow(cmd)
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		switch strings.ToUpper(name) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_TERMINAL_PROMPT", "GCM_INTERACTIVE":
		default:
			cmd.Env = append(cmd.Env, variable)
		}
	}
	// A cancelled command cannot remove its lock, which would block later ones.
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=Never", "GIT_OPTIONAL_LOCKS=0")
	// Git also reports warnings about its own files when a command succeeds.
	var output, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &diagnostics
	cmd.WaitDelay = 2 * time.Second // A hook can leave a helper that holds the output.
	run := process.RunOwned
	if ctx.Done() == nil {
		run = (*exec.Cmd).Run // The end of the app must not interrupt this command either.
	}
	err := run(cmd)
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return strings.TrimSpace(output.String()), nil
	case ctx.Err() != nil:
		return "", errors.New("Git 명령이 제한 시간 안에 끝나지 않았습니다")
	case errors.Is(err, exec.ErrNotFound):
		return "", errors.New("Git을 설치하고 PATH에서 실행할 수 있게 설정하세요")
	}
	for _, text := range []string{diagnostics.String(), output.String()} {
		if text = strings.TrimSpace(text); text != "" {
			return "", errors.New(text)
		}
	}
	return "", err
}

func (c Client) NewBinding(path, remote, branch string) (Binding, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	checkout, err := c.inspect(ctx, path)
	if err != nil {
		return Binding{}, err
	}
	if remote == "" || strings.HasPrefix(remote, "-") || !slices.Contains(checkout.Remotes, remote) {
		return Binding{}, errors.New("Git 원격 저장소를 선택하세요")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.HasPrefix(branch, "-") {
		return Binding{}, errors.New("Git 원격 브랜치를 확인하세요")
	}
	if _, err := c.Output(ctx, checkout.Path, "check-ref-format", "refs/heads/"+branch); err != nil {
		return Binding{}, errors.New("Git 원격 브랜치를 확인하세요")
	}
	return Binding{Path: checkout.Path, Remote: remote, LocalBranch: checkout.Branch, RemoteBranch: branch}, nil
}

// Operations prevents simultaneous transfers to a checkout shared by several project folders.
type Operations struct {
	running sync.Map // The function that cancels the transfer, by checkout.
}

func (binding Binding) checkout() string {
	if root, err := realpath.Resolve(binding.Path); err == nil {
		return root
	}
	return filepath.Clean(binding.Path)
}

func (ops *Operations) Running() bool {
	running := false
	ops.running.Range(func(any, any) bool {
		running = true
		return false
	})
	return running
}

// Cancel ends the transfer that is running in the checkout.
func (ops *Operations) Cancel(binding Binding) {
	if cancel, running := ops.running.Load(binding.checkout()); running {
		cancel.(context.CancelFunc)()
	}
}

// Transfer reports whether there were commits to pull or push.
func (ops *Operations) Transfer(c Client, binding Binding, push bool) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), transferLimit)
	defer cancel()
	key := binding.checkout()
	if _, running := ops.running.LoadOrStore(key, cancel); running {
		return false, errors.New("이 Git 작업 폴더에서 다른 작업이 실행 중입니다")
	}
	defer ops.running.Delete(key)
	transferred, err := c.transfer(ctx, binding, push)
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		err = ErrCanceled
	}
	return transferred, err
}

func (c Client) checkBinding(ctx context.Context, binding Binding, requireClean bool) error {
	checkout, err := c.inspect(ctx, binding.Path)
	if err != nil {
		return err
	}
	if !realpath.Same(checkout.Path, binding.Path) || checkout.Branch != binding.LocalBranch || !slices.Contains(checkout.Remotes, binding.Remote) ||
		binding.Remote == "" || strings.HasPrefix(binding.Remote, "-") {
		return errors.New("Git 작업 폴더의 브랜치나 원격 저장소가 바뀌었습니다. 연결을 확인하세요")
	}
	if !requireClean {
		return nil
	}
	status, err := c.Output(ctx, binding.Path, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("가져오기 전에 Git 작업 폴더의 수정 사항을 커밋하거나 보관하세요")
	}
	return nil
}

func (c Client) transfer(ctx context.Context, binding Binding, push bool) (bool, error) {
	if err := c.checkBinding(ctx, binding, !push); err != nil {
		return false, err
	}
	remoteRef := "refs/heads/" + binding.RemoteBranch
	if _, err := c.Output(ctx, binding.Path, "check-ref-format", remoteRef); err != nil {
		return false, errors.New("Git 원격 브랜치를 확인하세요")
	}
	if push {
		refspec := "refs/heads/" + binding.LocalBranch + ":" + remoteRef
		output, err := c.Output(ctx, binding.Path, "-c", fmt.Sprintf("remote.%s.mirror=false", binding.Remote),
			"push", "--no-follow-tags", "--recurse-submodules=no", "--porcelain", "--", binding.Remote, refspec)
		// The porcelain format marks a branch that was already up to date with "=".
		return err == nil && !strings.Contains("\n"+output, "\n=\t"), err
	}
	if _, err := c.Output(ctx, binding.Path, "fetch", "--no-auto-gc", "--recurse-submodules=no", "--", binding.Remote, remoteRef); err != nil {
		return false, err
	}
	// Pin this fetch before rechecking the checkout. Both the active branch
	// and tracked files can change during a long transfer.
	incoming, err := c.Output(ctx, binding.Path, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return false, err
	}
	if err := c.checkBinding(ctx, binding, true); err != nil {
		return false, err
	}
	// Ending Git from here on would leave the files half updated. The merge also
	// does the maintenance that the fetch left out.
	ctx = context.WithoutCancel(ctx)
	before, _ := c.Output(ctx, binding.Path, "rev-parse", "--verify", "HEAD") // An unborn branch has none.
	// The status above does not list ignored files, and Git would replace them
	// without a word.
	if _, err := c.Output(ctx, binding.Path, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", incoming); err != nil {
		return false, err
	}
	after, err := c.Output(ctx, binding.Path, "rev-parse", "--verify", "HEAD")
	return after != before, err
}
