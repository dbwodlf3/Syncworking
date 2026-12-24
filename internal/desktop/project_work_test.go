package desktop

import (
	"slices"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

func TestWorkOnTheSameFilesIsNamedAtBothTasks(t *testing.T) {
	task := func(id, writer, scope string) AgentTask {
		return AgentTask{ID: id, Writer: writer, Device: writer, FolderID: "app", PrivateEdit: true,
			taskStart: taskStart{Agent: "Codex", Title: id, Scope: scope}, taskUpdate: taskUpdate{Status: "working"}}
	}
	mine := task("mine", "My PC", "docs/guide.md\nfrontend")
	same := task("same", "Studio PC", "frontend/app.js")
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
}
