package desktop

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestGitFolderTransfersUsingRemote(t *testing.T) {
	client, err := gitrepo.Find(nil)
	if err != nil {
		t.Skip("Git is not installed")
	}
	root := t.TempDir()
	run := func(path string, args ...string) {
		t.Helper()
		if _, err := client.Output(context.Background(), path, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	remote, a, b := filepath.Join(root, "common.git"), filepath.Join(root, "A"), filepath.Join(root, "B")
	run(root, "init", "--bare", "-b", "main", remote)
	run(root, "clone", remote, a)
	run(a, "config", "user.name", "Syncworking Test")
	run(a, "config", "user.email", "syncworking@example.test")
	write(filepath.Join(a, "notes.txt"), "initial")
	run(a, "add", "notes.txt")
	run(a, "commit", "-m", "initial")
	run(a, "push", "origin", "main")
	run(root, "clone", remote, b)
	other := t.TempDir()
	makeProject := func(label, checkout string) (*Desktop, projects.Entry) {
		t.Helper()
		d := &Desktop{library: t.TempDir()}
		project, err := projects.New(label, []string{checkout, other})
		if err != nil {
			t.Fatal(err)
		}
		entry := projects.Entry{ID: project.ID, Project: project, Role: "host"}
		if err := d.registry().Save(entry); err != nil {
			t.Fatal(err)
		}
		if err := d.SaveGitFolder(entry.ID, project.Folders[0].ID, checkout, "origin", "main"); err != nil {
			t.Fatal(err)
		}
		return d, entry
	}
	first, firstEntry := makeProject("A", a)
	second, secondEntry := makeProject("B", b)
	firstFolder, secondFolder := firstEntry.Project.Folders[0].ID, secondEntry.Project.Folders[0].ID
	if _, err := first.PushGitFolder(firstEntry.ID, firstEntry.Project.Folders[1].ID); err == nil {
		t.Fatal("the unconnected folder inherited another folder's Git link")
	}
	write(filepath.Join(a, "notes.txt"), "from A")
	run(a, "commit", "-am", "edited on A")
	for _, want := range []bool{true, false} {
		if pushed, err := first.PushGitFolder(firstEntry.ID, firstFolder); err != nil || pushed != want {
			t.Fatalf("pushed = %v, %v; want %v", pushed, err, want)
		}
	}
	write(filepath.Join(b, "notes.txt"), "uncommitted")
	if _, err := second.PullGitFolder(secondEntry.ID, secondFolder); err == nil {
		t.Fatal("pull accepted uncommitted changes")
	}
	run(b, "restore", "notes.txt")
	for _, want := range []bool{true, false} {
		if pulled, err := second.PullGitFolder(secondEntry.ID, secondFolder); err != nil || pulled != want {
			t.Fatalf("pulled = %v, %v; want %v", pulled, err, want)
		}
	}
	if checkout, err := first.InspectGitCheckout(other); err != nil || checkout.Path != "" {
		t.Fatalf("plain folder: %+v, %v", checkout, err)
	}
	if err := first.SaveGitFolder(firstEntry.ID, firstFolder, other, "origin", "main"); err == nil {
		t.Fatal("a plain folder was accepted as a checkout")
	}
	if contents, err := os.ReadFile(filepath.Join(b, "notes.txt")); err != nil || string(contents) != "from A" {
		t.Fatalf("B checkout contents = %q, %v", contents, err)
	}
	if err := second.RemoveGitFolder(secondEntry.ID, secondFolder); err != nil {
		t.Fatal(err)
	}
	if _, err := second.PullGitFolder(secondEntry.ID, secondFolder); err == nil {
		t.Fatal("pull succeeded after the folder was disconnected")
	}
}

func TestCanceledGitTransferEndsItsProcesses(t *testing.T) {
	client, err := gitrepo.Find(nil)
	if err != nil {
		t.Skip("Git is not installed")
	}
	started, ended := make(chan struct{}, 1), make(chan struct{}, 1)
	remote := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		ended <- struct{}{}
	}))
	defer remote.Close()
	defer remote.CloseClientConnections()
	wait := func(event <-chan struct{}, problem string) {
		t.Helper()
		select {
		case <-event:
		case <-time.After(20 * time.Second):
			t.Fatal(problem)
		}
	}
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Workspace")
	folder := entry.Project.Folders[0]
	for _, args := range [][]string{{"init", "-b", "main"}, {"config", "user.name", "Syncworking Test"},
		{"config", "user.email", "syncworking@example.test"}, {"config", "http.proxy", ""},
		{"commit", "--allow-empty", "-m", "initial"}, {"remote", "add", "origin", remote.URL}} {
		if _, err := client.Output(t.Context(), folder.Path, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	if err := d.CancelGitFolder(entry.ID, folder.ID); err == nil {
		t.Fatal("canceled a transfer of a folder without a Git link")
	}
	if err := d.SaveGitFolder(entry.ID, folder.ID, folder.Path, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := d.PushGitFolder(entry.ID, folder.ID)
		result <- err
	}()
	wait(started, "the push did not reach the remote")
	if reason := d.interruptions().first(); reason != "git" {
		t.Errorf("an update waits for %q during a push", reason)
	}
	if _, err := d.PullGitFolder(entry.ID, folder.ID); err == nil || !strings.Contains(err.Error(), "다른 작업") {
		t.Fatal("started a second transfer in the same checkout", err)
	}
	if err := d.CancelGitFolder(entry.ID, folder.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if code := string(MarshalError(err)); code != `{"code":"git-cancelled"}` {
			t.Fatal("canceled push returned", err, code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the canceled push did not return")
	}
	wait(ended, "the push went on in the background")
}

func TestGitCheckoutRejectsSharedExecutable(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Workspace")
	folder := entry.Project.Folders[0].Path
	binary := "git"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if err := os.WriteFile(filepath.Join(folder, binary), nil, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder)
	if _, err := d.InspectGitCheckout(folder); err == nil || !strings.Contains(err.Error(), "공유 폴더 밖") {
		t.Fatal("expected the shared Git path to be rejected before launch", err)
	}
}
