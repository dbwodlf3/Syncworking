package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The fixture stands for an app that ends while it pulls.
func TestMain(m *testing.M) {
	if path := os.Getenv("SYNCWORKING_PULL_FIXTURE"); path != "" {
		client, err := Find(nil)
		if err == nil {
			_, err = new(Operations).Transfer(client, testBinding(path), false)
		}
		if err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testBinding(path string) Binding {
	return Binding{Path: path, Remote: "origin", LocalBranch: "main", RemoteBranch: "main"}
}

// testCheckout returns a clean checkout of a remote with one commit.
func testCheckout(t *testing.T) (Client, Binding) {
	t.Helper()
	client, err := Find(nil)
	if err != nil {
		t.Skip("Git is not installed")
	}
	root := t.TempDir()
	remote, path := filepath.Join(root, "remote.git"), filepath.Join(root, "checkout")
	run(t, client, root, "init", "--bare", "-b", "main", remote)
	run(t, client, root, "clone", remote, path)
	run(t, client, path, "config", "user.name", "Syncworking Test")
	run(t, client, path, "config", "user.email", "syncworking@example.test")
	run(t, client, path, "config", "maintenance.auto", "false") // It would go on in the background after a commit.
	run(t, client, path, "commit", "--allow-empty", "-m", "initial")
	run(t, client, path, "push", "origin", "main")
	return client, testBinding(path)
}

func run(t *testing.T, client Client, path string, args ...string) string {
	t.Helper()
	output, err := client.Output(t.Context(), path, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return output
}

// testScript writes a shell script that Git can start and returns its command.
func testScript(t *testing.T, lines string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+lines), 0700); err != nil {
		t.Fatal(err)
	}
	return "'" + filepath.ToSlash(path) + "'"
}

// Git also accepts a directory that holds the files of a repository itself. The
// app needs a .git, which stays on this PC.
func TestFilesOfARepositoryAreNotACheckout(t *testing.T) {
	client, binding := testCheckout(t)
	files := filepath.Join(binding.Path, "files")
	if err := os.CopyFS(files, os.DirFS(filepath.Join(binding.Path, ".git"))); err != nil {
		t.Fatal(err)
	}
	run(t, client, files, "config", "--file", "config", "core.worktree", ".")
	if checkout, err := client.Inspect(files); err == nil {
		t.Errorf("accepted %+v", checkout)
	}
	binding.Path = files
	if _, err := new(Operations).Transfer(client, binding, false); err == nil {
		t.Error("pulled into it")
	}
}

func TestGitWarningIsNotAChange(t *testing.T) {
	client, binding := testCheckout(t)
	graph := filepath.Join(binding.Path, ".git", "objects", "info", "commit-graph")
	if err := os.WriteFile(graph, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := new(Operations).Transfer(client, binding, false); err != nil {
		t.Error("pull into a clean checkout:", err)
	}
	t.Setenv("GIT_TRACE", "1")
	checkout, err := client.Inspect(binding.Path)
	if err != nil || checkout.Branch != "main" || !slices.Equal(checkout.Remotes, []string{"origin"}) {
		t.Errorf("checkout with diagnostics = %+v, %v", checkout, err)
	}
}

func TestLocalBranchWithMatchingTag(t *testing.T) {
	client, binding := testCheckout(t)
	run(t, client, binding.Path, "tag", "main")
	checkout, err := client.Inspect(binding.Path)
	if err != nil || checkout.Branch != "main" {
		t.Fatalf("branch with matching tag: %q, %v", checkout.Branch, err)
	}
	if pushed, err := new(Operations).Transfer(client, binding, true); err != nil || pushed {
		t.Fatalf("expected an unchanged branch, got %v, %v", pushed, err)
	}
}

func TestPullRechecksCheckoutAfterFetch(t *testing.T) {
	for _, change := range []string{"switched branch", "edited file"} {
		t.Run(change, func(t *testing.T) {
			client, binding := testCheckout(t)
			dir := binding.Path
			local := filepath.Join(dir, "local.txt")
			if err := os.WriteFile(local, []byte("original\n"), 0600); err != nil {
				t.Fatal(err)
			}
			run(t, client, dir, "add", "local.txt")
			run(t, client, dir, "commit", "-m", "local file")
			before := run(t, client, dir, "rev-parse", "HEAD")
			run(t, client, dir, "branch", "other")
			run(t, client, dir, "commit", "--allow-empty", "-m", "incoming")
			run(t, client, dir, "push", "origin", "main")
			run(t, client, dir, "reset", "--keep", before)

			// The remote helper runs between the initial check and the merge.
			edit := "echo edited > '" + filepath.ToSlash(local) + "'"
			if change == "switched branch" {
				edit = "git -C '" + filepath.ToSlash(dir) + "' symbolic-ref HEAD refs/heads/other"
			}
			helper := testScript(t, "set -e\n"+edit+"\nexec git-upload-pack \"$@\"\n")
			run(t, client, dir, "config", "remote.origin.uploadpack", helper)
			if pulled, err := new(Operations).Transfer(client, binding, false); err == nil || pulled {
				t.Errorf("updated a checkout that changed during fetch: %v, %v", pulled, err)
			}
			if got := run(t, client, dir, "rev-parse", "HEAD"); got != before {
				t.Errorf("updated HEAD to %s", got)
			}
			if change == "switched branch" {
				if head := run(t, client, dir, "symbolic-ref", "HEAD"); head != "refs/heads/other" {
					t.Fatalf("branch = %q", head)
				}
			} else if got, err := os.ReadFile(local); err != nil || strings.TrimSpace(string(got)) != "edited" {
				t.Fatalf("local change = %q, %v", got, err)
			}
		})
	}
}

// An ignored file can be the only copy of its content, for example an .env file.
func TestPullKeepsIgnoredFiles(t *testing.T) {
	client, binding := testCheckout(t)
	local := filepath.Join(binding.Path, "local.txt")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(binding.Path, ".gitignore"), "local.txt\n")
	run(t, client, binding.Path, "add", ".gitignore")
	run(t, client, binding.Path, "commit", "-m", "ignore it")
	write(local, "from a colleague")
	run(t, client, binding.Path, "add", "-f", "local.txt")
	run(t, client, binding.Path, "commit", "-m", "add it")
	run(t, client, binding.Path, "push", "origin", "main")
	run(t, client, binding.Path, "reset", "--hard", "HEAD~1")
	write(local, "only here")
	if _, err := new(Operations).Transfer(client, binding, false); err == nil || !strings.Contains(err.Error(), "local.txt") {
		t.Error("the pull does not name the file that is in its way:", err)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "only here" {
		t.Fatalf("the pull has replaced an ignored file: %q, %v", data, err)
	}
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	if pulled, err := new(Operations).Transfer(client, binding, false); err != nil || !pulled {
		t.Fatal("the pull still fails:", pulled, err)
	}
}

// slowPull is a checkout with a commit to pull. Git creates started when it has
// reached the file of that commit, and waits there until finish exists.
type slowPull struct {
	client                    Client
	binding                   Binding
	commit                    string
	received, started, finish string
}

func newSlowPull(t *testing.T) slowPull {
	t.Helper()
	client, binding := testCheckout(t)
	signals := t.TempDir()
	pull := slowPull{
		client: client, binding: binding, received: filepath.Join(binding.Path, "notes.txt"),
		started: filepath.Join(signals, "started"), finish: filepath.Join(signals, "finish"),
	}
	for path, contents := range map[string]string{pull.received: "from the remote", filepath.Join(binding.Path, ".gitattributes"): "*.txt filter=slow"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(t, client, binding.Path, "add", ".")
	run(t, client, binding.Path, "commit", "-m", "notes")
	run(t, client, binding.Path, "push", "origin", "main")
	pull.commit = run(t, client, binding.Path, "rev-parse", "HEAD")
	run(t, client, binding.Path, "reset", "--hard", "HEAD~1")
	run(t, client, binding.Path, "config", "filter.slow.smudge", testScript(t,
		"echo > '"+filepath.ToSlash(pull.started)+"'\nuntil [ -e '"+filepath.ToSlash(pull.finish)+"' ]; do sleep 0.02; done\ncat\n"))
	return pull
}

func await(t *testing.T, description string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ready(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out: ", description)
		}
	}
}

func (pull slowPull) awaitFiles(t *testing.T) {
	t.Helper()
	await(t, "the pull did not reach the files", func() bool {
		_, err := os.Stat(pull.started)
		return err == nil
	})
}

func (pull slowPull) checkFiles(t *testing.T) {
	t.Helper()
	if contents, err := os.ReadFile(pull.received); err != nil || string(contents) != "from the remote" {
		t.Errorf("received %q, %v", contents, err)
	}
	if status := run(t, pull.client, pull.binding.Path, "status", "--porcelain"); status != "" {
		t.Errorf("after the pull: status %q", status)
	}
}

func TestCancelLetsGitFinishTheFiles(t *testing.T) {
	pull := newSlowPull(t)
	var ops Operations
	type result struct {
		pulled bool
		err    error
	}
	done := make(chan result, 1)
	go func() {
		pulled, err := ops.Transfer(pull.client, pull.binding, false)
		done <- result{pulled, err}
	}()
	pull.awaitFiles(t)
	ops.Cancel(pull.binding)
	if err := os.WriteFile(pull.finish, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || !got.pulled || ops.Running() {
		t.Fatalf("pulled = %v, %v, running %v", got.pulled, got.err, ops.Running())
	}
	pull.checkFiles(t)
}

func TestGitFinishesTheFilesWithoutTheApp(t *testing.T) {
	pull := newSlowPull(t)
	app := exec.Command(os.Args[0])
	app.Env = append(os.Environ(), "SYNCWORKING_PULL_FIXTURE="+pull.binding.Path)
	app.Stderr = os.Stderr
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	// Git waits for this file, also when the test fails.
	defer os.WriteFile(pull.finish, nil, 0600)
	pull.awaitFiles(t)
	if err := app.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = app.Wait()
	if err := os.WriteFile(pull.finish, nil, 0600); err != nil {
		t.Fatal(err)
	}
	await(t, "Git did not finish the update", func() bool {
		return run(t, pull.client, pull.binding.Path, "rev-parse", "HEAD") == pull.commit
	})
	pull.checkFiles(t)
	// Windows keeps the working directory of a program that still runs.
	await(t, "Git did not end", func() bool { return os.Rename(pull.binding.Path, pull.binding.Path+"-done") == nil })
}
