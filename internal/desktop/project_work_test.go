package desktop

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestWorkOnTheSameFilesIsNamedAtBothTasks(t *testing.T) {
	task := func(id, writer, scope string) AgentTask {
		return AgentTask{ID: id, Writer: writer, Device: writer, FolderID: "app", PrivateEdit: true,
			taskStart: taskStart{Agent: "Codex", Title: id, Scope: scope}, taskUpdate: taskUpdate{Status: "working"}}
	}
	mine := task("mine", "My PC", "docs/guide.md\nfrontend")
	same := task("same", "Studio PC", "frontend/app.js")
	same.InUnsharedWorktree = true
	changed := task("changed", "Notebook", "tests")
	changed.Checkpoint = &agentapi.Checkpoint{ChangedPaths: []string{"docs/guide.md"}}
	own, elsewhere, finished, whole, unnamed := task("own", "My PC", "frontend"), task("elsewhere", "Studio PC", "frontend"),
		task("finished", "Studio PC", "frontend"), task("whole", "Studio PC", "."), task("unnamed", "Studio PC", "frontend")
	elsewhere.FolderID, finished.Status, unnamed.Provisional = "other", "completed", true
	claims := openClaims([]AgentTask{mine, same, changed, own, elsewhere, finished, whole, unnamed})
	for _, check := range []struct {
		task  AgentTask
		names []string
	}{{mine, []string{"same", "changed"}}, {same, []string{"mine", "own"}}, {changed, []string{"mine"}}, {whole, nil}, {finished, nil}, {unnamed, nil}} {
		var names []string
		for _, match := range overlapsWith(check.task, claims) {
			names = append(names, match.Title)
		}
		if !slices.Equal(names, check.names) {
			t.Errorf("%s overlaps with %v, want %v", check.task.ID, names, check.names)
		}
	}
	if match := overlapsWith(same, claims)[0]; match.Device != "My PC" || !slices.Equal(match.Paths, []string{"frontend"}) {
		t.Errorf("overlap names %+v", match)
	}
	if !overlapsWith(mine, claims)[0].InUnsharedWorktree {
		t.Error("lost the other task's worktree status")
	}
}

func TestWorkHistoryIncludesEntriesAtThePageBoundary(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "History")
	writer, err := manifest.WriterID(d.projectManifestDir(entry))
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC().Add(-48 * time.Hour)
	for i := range 4 {
		storeTask(t, d, entry, AgentTask{
			ID: fmt.Sprintf("%032x", i), ProjectID: entry.Project.ID, Writer: writer,
			taskStart:  taskStart{Agent: "Editor", Title: "Check", Scope: "."},
			taskUpdate: taskUpdate{Status: "completed", Revision: 1}, CreatedAt: when, UpdatedAt: when,
		})
	}
	for n := 0; n <= 4; n++ {
		work, err := d.ProjectWork(entry.ID, n)
		if err != nil || work.Finished != 4 || len(work.Tasks) != n {
			t.Fatalf("asked for %d entries, got %d of %d: %v", n, len(work.Tasks), work.Finished, err)
		}
		for i, task := range work.Tasks {
			if task.ID != fmt.Sprintf("%032x", i) {
				t.Fatal("unstable history order", task.ID)
			}
		}
	}
}
