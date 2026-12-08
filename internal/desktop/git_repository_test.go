package desktop

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
	run(a, "config", "user.name", "SyncWorking Test")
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
	if _, err := first.PushGitFolder(firstEntry.ID, firstFolder); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(b, "notes.txt"), "uncommitted")
	if _, err := second.PullGitFolder(secondEntry.ID, secondFolder); err == nil {
		t.Fatal("pull accepted uncommitted changes")
	}
	run(b, "restore", "notes.txt")
	if _, err := second.PullGitFolder(secondEntry.ID, secondFolder); err != nil {
		t.Fatal(err)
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
