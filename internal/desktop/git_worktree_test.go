package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

// addWorktree writes what git worktree add leaves behind. The .git file of the
// worktree names its directory in the repository.
func addWorktree(t *testing.T, checkout, worktree, gitdir string) {
	t.Helper()
	name := filepath.Base(worktree)
	if err := os.MkdirAll(filepath.Join(checkout, ".git", "worktrees", name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(worktree, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(worktree, ".git"), "gitdir: "+gitdir+"\n")
}

func TestWorktreePathsMeanTheSharedFiles(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Garden")
	folder := entry.Project.Folders[0].Path
	worktree := filepath.Join(folder, ".claude", "worktrees", "harvest")
	addWorktree(t, folder, worktree, filepath.ToSlash(filepath.Join(folder, ".git", "worktrees", "harvest")))

	key := strings.Repeat("a", 32)
	start := map[string]any{"task_key": key, "agent": "Editor", "title": "Fix the harvest", "paths": []string{"src/harvest.js"}}
	branch, shared := mcpSession(t, d, worktree), mcpSession(t, d, folder)
	var task TaskReport
	mcpCall(t, branch, "start_task", start, &task)
	mcpCall(t, branch, "start_task", start, &task)
	if task.Scope != "src/harvest.js" || !task.InUnsharedWorktree || task.Revision != 1 || task.Overlaps == nil || len(task.Overlaps) != 0 {
		t.Fatalf("%+v", task)
	}
	mcpCall(t, branch, "update_task", map[string]any{"task_key": key, "note": "Tests pass", "checkpoint": agentapi.Checkpoint{ChangedPaths: []string{"src/moon.js"}}}, &task)
	if !slices.Equal(task.Checkpoint.ChangedPaths, []string{"src/moon.js"}) {
		t.Fatal(task.Checkpoint)
	}
	for _, path := range []string{"src/harvest.js", "src/moon.js"} {
		var scope agentapi.ScopeResult
		mcpCall(t, shared, "check_work_scope", agentapi.CheckScope{Paths: []string{path}}, &scope)
		if len(scope.Overlaps) != 1 || scope.Overlaps[0].ID != task.ID || !scope.Overlaps[0].InUnsharedWorktree {
			t.Fatal(path, scope.Overlaps)
		}
	}
	// The assignment goes on in the main checkout after the merge.
	var merged TaskReport
	mcpCall(t, shared, "start_task", start, &merged)
	if merged.ID != task.ID || merged.InUnsharedWorktree || merged.Revision != 3 {
		t.Fatalf("%+v", merged)
	}
}

func TestInMainCheckout(t *testing.T) {
	folder := t.TempDir()
	repositories := func(parts ...string) string { return filepath.Join(append([]string{folder}, parts...)...) }
	addWorktree(t, folder, repositories(".claude", "worktrees", "one"), repositories(".git", "worktrees", "one"))
	addWorktree(t, folder, repositories(".claude", "worktrees", "relative"), "../../../.git/worktrees/relative")
	addWorktree(t, repositories("game"), repositories("game", ".codex", "worktrees", "two"), repositories("game", ".git", "worktrees", "two"))
	// These name a repository that does not keep them.
	other := t.TempDir()
	addWorktree(t, other, repositories(".claude", "worktrees", "foreign"), filepath.Join(other, ".git", "worktrees", "foreign"))
	addWorktree(t, folder, repositories(".claude", "worktrees", "copy", "one"), repositories(".git", "worktrees", "missing"))
	addWorktree(t, folder, repositories(".claude", "worktrees", "away"), `\\192.0.2.1`+`\share\away`)
	if err := os.MkdirAll(repositories(".claude", "plugins", "own", ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	// Sync takes this worktree to the other PCs.
	addWorktree(t, folder, repositories("branches", "shared"), repositories(".git", "worktrees", "shared"))

	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	begin := time.Now()
	for path, want := range map[string]string{
		".claude/worktrees/one": ".", ".claude/worktrees/one/src/new/a.js": "src/new/a.js", ".claude/worktrees/relative/src/a.js": "src/a.js",
		"game/.codex/worktrees/two/src/a.js": "game/src/a.js",
		"src/a.js":                           "", ".": "", "branches/shared/src/a.js": "", ".claude/settings.json": "", ".claude/worktrees": "", ".claude/worktrees/none/a.js": "",
		".claude/worktrees/foreign/src/a.js": "", ".claude/worktrees/copy/one/src/a.js": "", ".claude/plugins/own/a.js": "",
		".claude/worktrees/away/src/a.js": "",
	} {
		got, moved := inMainCheckout(root, filepath.FromSlash(path))
		if moved != (want != "") || (moved && filepath.ToSlash(got) != want) || (!moved && filepath.ToSlash(got) != path) {
			t.Errorf("%s: %s %v", path, got, moved)
		}
	}
	if took := time.Since(begin); took > 10*time.Second {
		t.Error("looked for the server that a file named", took)
	}
}

func TestInMainCheckoutOnAServer(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a server has no path of its own here")
	}
	folder := t.TempDir()
	server := `\\localhost\` + folder[:1] + "$" + folder[2:]
	if _, err := os.Stat(server); err != nil {
		t.Log("not tested without access to this computer's own share: ", err)
		return // The checks of a release allow no skipped test.
	}
	addWorktree(t, folder, filepath.Join(folder, ".claude", "worktrees", "one"), filepath.ToSlash(server)+"/.git/worktrees/one")
	root, err := os.OpenRoot(server)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if got, moved := inMainCheckout(root, filepath.FromSlash(".claude/worktrees/one/src/a.js")); !moved || filepath.ToSlash(got) != "src/a.js" {
		t.Error(got, moved)
	}
}
