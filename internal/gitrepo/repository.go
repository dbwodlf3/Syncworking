package gitrepo

import (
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
)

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
	if !filepath.IsAbs(path) {
		return Checkout{}, errors.New("Git 작업 폴더를 선택하세요")
	}
	root, err := c.Output(ctx, path, "rev-parse", "--show-toplevel")
	if err != nil {
		return Checkout{}, err
	}
	root = filepath.FromSlash(root)
	branch, err := c.Output(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return Checkout{}, errors.New("Git 작업 폴더에서 로컬 브랜치를 먼저 선택하세요")
	}
	remotes, err := c.Output(ctx, root, "remote")
	if err != nil {
		return Checkout{}, err
	}
	return Checkout{Path: root, Branch: branch, Remotes: strings.Fields(remotes)}, nil
}

// Output runs Git in a checkout with the app's noninteractive environment.
func (c Client) Output(ctx context.Context, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, c.executable, append([]string{"-C", path, "-c", "protocol.ext.allow=never"}, args...)...)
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
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=Never")
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", errors.New("Git 명령이 제한 시간 안에 끝나지 않았습니다")
	}
	text := strings.TrimSpace(string(output))
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("Git을 설치하고 PATH에서 실행할 수 있게 설정하세요")
		}
		if text != "" {
			return "", errors.New(text)
		}
		return "", err
	}
	return text, nil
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
	checkouts sync.Map
}

func (ops *Operations) Transfer(c Client, binding Binding, push bool) (string, error) {
	// A checkout may be assigned to more than one project folder.
	key := filepath.Clean(binding.Path)
	if root, err := filepath.EvalSymlinks(key); err == nil {
		key = root
	}
	operation, _ := ops.checkouts.LoadOrStore(key, &sync.Mutex{})
	lock := operation.(*sync.Mutex)
	if !lock.TryLock() {
		return "", errors.New("이 Git 작업 폴더에서 다른 작업이 실행 중입니다")
	}
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	checkout, err := c.inspect(ctx, binding.Path)
	if err != nil {
		return "", err
	}
	relative, pathErr := filepath.Rel(checkout.Path, binding.Path)
	if pathErr != nil || relative != "." || checkout.Branch != binding.LocalBranch || !slices.Contains(checkout.Remotes, binding.Remote) ||
		binding.Remote == "" || strings.HasPrefix(binding.Remote, "-") {
		return "", errors.New("Git 작업 폴더의 브랜치나 원격 저장소가 바뀌었습니다. 연결을 확인하세요")
	}
	remoteRef := "refs/heads/" + binding.RemoteBranch
	if _, err := c.Output(ctx, checkout.Path, "check-ref-format", remoteRef); err != nil {
		return "", errors.New("Git 원격 브랜치를 확인하세요")
	}
	if push {
		refspec := "refs/heads/" + binding.LocalBranch + ":" + remoteRef
		return c.Output(ctx, checkout.Path, "-c", fmt.Sprintf("remote.%s.mirror=false", binding.Remote),
			"push", "--no-follow-tags", "--recurse-submodules=no", "--porcelain", "--", binding.Remote, refspec)
	}
	status, err := c.Output(ctx, checkout.Path, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", err
	}
	if status != "" {
		return "", errors.New("가져오기 전에 Git 작업 폴더의 수정 사항을 커밋하거나 보관하세요")
	}
	return c.Output(ctx, checkout.Path, "pull", "--ff-only", "--no-rebase", "--no-autostash",
		"--recurse-submodules=no", "--", binding.Remote, remoteRef)
}
