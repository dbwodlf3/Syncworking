package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type GitBinding struct {
	Path         string
	Remote       string
	LocalBranch  string
	RemoteBranch string
}

type GitCheckout struct {
	Path    string
	Branch  string
	Remotes []string
}

func (d *Desktop) InspectGitCheckout(path string) (GitCheckout, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return inspectGitCheckout(ctx, path)
}

func inspectGitCheckout(ctx context.Context, path string) (GitCheckout, error) {
	if !filepath.IsAbs(path) {
		return GitCheckout{}, errors.New("Git 작업 폴더를 선택하세요")
	}
	root, err := gitOutput(ctx, path, "rev-parse", "--show-toplevel")
	if err != nil {
		return GitCheckout{}, err
	}
	root = filepath.FromSlash(root)
	branch, err := gitOutput(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return GitCheckout{}, errors.New("Git 작업 폴더에서 로컬 브랜치를 먼저 선택하세요")
	}
	remotes, err := gitOutput(ctx, root, "remote")
	if err != nil {
		return GitCheckout{}, err
	}
	return GitCheckout{Path: root, Branch: branch, Remotes: strings.Fields(remotes)}, nil
}

func gitOutput(ctx context.Context, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", path, "-c", "protocol.ext.allow=never"}, args...)...)
	prepareProcess(cmd)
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

func (d *Desktop) SaveGitFolder(id, folderID, path, remote, branch string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	checkout, err := inspectGitCheckout(ctx, path)
	if err != nil {
		return err
	}
	if remote == "" || strings.HasPrefix(remote, "-") || !slices.Contains(checkout.Remotes, remote) {
		return errors.New("Git 원격 저장소를 선택하세요")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.HasPrefix(branch, "-") {
		return errors.New("Git 원격 브랜치를 확인하세요")
	}
	if _, err := gitOutput(ctx, checkout.Path, "check-ref-format", "refs/heads/"+branch); err != nil {
		return errors.New("Git 원격 브랜치를 확인하세요")
	}
	binding := &GitBinding{Path: checkout.Path, Remote: remote, LocalBranch: checkout.Branch, RemoteBranch: branch}
	return d.saveGitFolder(id, folderID, binding)
}

func (d *Desktop) RemoveGitFolder(id, folderID string) error {
	return d.saveGitFolder(id, folderID, nil)
}

func (d *Desktop) saveGitFolder(id, folderID string, binding *GitBinding) error {
	ws, unlock := d.lockProject(id)
	defer unlock()
	return ws.saveGitFolder(id, folderID, binding)
}

func (ws *App) saveGitFolder(id, folderID string, binding *GitBinding) error {
	entry, err := ws.readEntry(id)
	if err != nil {
		return err
	}
	if !hasGitProjectFolder(entry, folderID) {
		return errors.New("프로젝트 폴더를 찾을 수 없습니다")
	}
	if entry.GitFolders == nil {
		entry.GitFolders = make(map[string]GitBinding)
	}
	if binding == nil {
		delete(entry.GitFolders, folderID)
	} else {
		entry.GitFolders[folderID] = *binding
	}
	if err := ws.saveEntry(entry); err != nil {
		return err
	}
	if ws.active != nil {
		ws.active.GitFolders = maps.Clone(entry.GitFolders)
	}
	return nil
}

func hasGitProjectFolder(entry ProjectEntry, folderID string) bool {
	return slices.ContainsFunc(entry.Project.Folders, func(folder ProjectFolder) bool { return folder.ID == folderID })
}

func (d *Desktop) PullGitFolder(id, folderID string) (string, error) {
	return d.runGitFolder(id, folderID, false)
}

func (d *Desktop) PushGitFolder(id, folderID string) (string, error) {
	return d.runGitFolder(id, folderID, true)
}

func (d *Desktop) runGitFolder(id, folderID string, push bool) (string, error) {
	entry, err := d.registry().readEntry(id)
	if err != nil {
		return "", err
	}
	binding, ok := entry.GitFolders[folderID]
	if !ok || !hasGitProjectFolder(entry, folderID) {
		return "", errors.New("이 폴더에 Git 공동 저장소를 먼저 연결하세요")
	}
	// A checkout may be assigned to more than one project folder.
	key := filepath.Clean(binding.Path)
	if root, err := filepath.EvalSymlinks(key); err == nil {
		key = root
	}
	operation, _ := d.gitOperations.LoadOrStore(key, &sync.Mutex{})
	lock := operation.(*sync.Mutex)
	if !lock.TryLock() {
		return "", errors.New("이 Git 작업 폴더에서 다른 작업이 실행 중입니다")
	}
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	checkout, err := inspectGitCheckout(ctx, binding.Path)
	if err != nil {
		return "", err
	}
	relative, pathErr := filepath.Rel(checkout.Path, binding.Path)
	if pathErr != nil || relative != "." || checkout.Branch != binding.LocalBranch || !slices.Contains(checkout.Remotes, binding.Remote) ||
		binding.Remote == "" || strings.HasPrefix(binding.Remote, "-") {
		return "", errors.New("Git 작업 폴더의 브랜치나 원격 저장소가 바뀌었습니다. 연결을 확인하세요")
	}
	remoteRef := "refs/heads/" + binding.RemoteBranch
	if _, err := gitOutput(ctx, checkout.Path, "check-ref-format", remoteRef); err != nil {
		return "", errors.New("Git 원격 브랜치를 확인하세요")
	}
	if push {
		refspec := "refs/heads/" + binding.LocalBranch + ":" + remoteRef
		return gitOutput(ctx, checkout.Path, "-c", fmt.Sprintf("remote.%s.mirror=false", binding.Remote),
			"push", "--no-follow-tags", "--recurse-submodules=no", "--porcelain", "--", binding.Remote, refspec)
	}
	status, err := gitOutput(ctx, checkout.Path, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", err
	}
	if status != "" {
		return "", errors.New("가져오기 전에 Git 작업 폴더의 수정 사항을 커밋하거나 보관하세요")
	}
	return gitOutput(ctx, checkout.Path, "pull", "--ff-only", "--no-rebase", "--no-autostash",
		"--recurse-submodules=no", "--", binding.Remote, remoteRef)
}
