package desktop

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Called after the two Syncthing instances reconnect with different saved edits.
func verifySyncedConflictThroughMCP(t *testing.T, d *Desktop, original, copyPath string) {
	t.Helper()
	// The original and the new copy can arrive in separate sync operations.
	var left, right string
	awaitPeer(t, "both offline versions to arrive", func() bool {
		a, aerr := os.ReadFile(original)
		b, berr := os.ReadFile(copyPath)
		left, right = string(a), string(b)
		return aerr == nil && berr == nil && ((left == "host offline edit" && right == "guest offline edit") ||
			(left == "guest offline edit" && right == "host offline edit"))
	})
	client := mcpSession(t, d, filepath.Dir(original))
	pair := agentapi.ConflictPair{Original: filepath.Base(original), Copy: filepath.Base(copyPath)}
	var scope agentapi.ScopeResult
	mcpCall(t, client, "check_work_scope", agentapi.CheckScope{Paths: []string{pair.Original}}, &scope)
	if scope.FileConflicts == nil || scope.FileConflicts.Status != conflicts.Ready || !slices.Equal(scope.FileConflicts.Pairs, []agentapi.ConflictPair{pair}) {
		t.Fatal("missing synced conflict in planned edits", scope.FileConflicts)
	}
	var compared agentapi.FileComparison
	mcpCall(t, client, "compare_workspace_conflict", pair, &compared)
	if compared.Mode != "diff" || len(compared.Hunks) != 1 || len(compared.Hunks[0]) != 2 {
		t.Fatal("missing offline edits in conflict comparison", compared)
	}
	if compared.Hunks[0][0].Text != left || compared.Hunks[0][1].Text != right {
		t.Fatal("unexpected versions in conflict comparison", compared)
	}
}

func TestWorkspaceConflictReviewThroughMCP(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	d.scanFileConflicts()
	entry := registerAgentProject(t, d, "Notes")
	folder := entry.Project.Folders[0]
	sibling := projects.Folder{ID: entry.ID + "-02", Name: "Other", Path: t.TempDir()}
	entry.Project.Folders = append(entry.Project.Folders, sibling)
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	workdir := filepath.Join(folder.Path, "docs")
	if err := os.MkdirAll(filepath.Join(workdir, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	const original = "meeting.txt"
	const first = "meeting.sync-conflict-20261204-101000-AAAAAAA.txt"
	const second = "meeting.sync-conflict-20261204-102000-BBBBBBB.txt"
	for _, dir := range []string{folder.Path, sibling.Path, filepath.Join(workdir, ".codex"), workdir} {
		putFixture(t, filepath.Join(dir, original), "original")
		putFixture(t, filepath.Join(dir, first), "copy")
	}
	putFixture(t, filepath.Join(workdir, second), "later")
	putFixture(t, filepath.Join(workdir, "credentials.sync-conflict-20261204-101000-AAAAAAA.json"), "local")
	putFixture(t, filepath.Join(workdir, "credentials.sync-conflict-20261204-101000-AAAAAAA.json~"), "local backup")

	client := mcpSession(t, d, workdir)
	if !strings.Contains(client.InitializeResult().Instructions, "compare_workspace_conflict") {
		t.Fatal("the session did not explain the conflict comparison tool")
	}
	start := map[string]any{"task_key": strings.Repeat("a", 32), "agent": "Editor", "title": "Edit meeting notes", "paths": []string{original}}
	var task TaskReport
	mcpCall(t, client, "start_task", start, &task)
	if task.FileConflicts == nil || task.FileConflicts.Status != conflicts.Pending {
		t.Fatal("a new share reported a completed scan", task.FileConflicts)
	}

	d.scanFileConflicts()
	mcpCall(t, client, "start_task", start, &task)
	want := []agentapi.ConflictPair{{Original: original, Copy: first}, {Original: original, Copy: second}}
	if task.Revision != 1 || task.FileConflicts.Status != conflicts.Ready || task.FileConflicts.Total != 2 || !slices.Equal(task.FileConflicts.Pairs, want) {
		t.Fatal("unexpected conflict pairs on task retry", task.FileConflicts)
	}
	check := func(name string) *agentapi.ScopeConflicts {
		t.Helper()
		var scope agentapi.ScopeResult
		mcpCall(t, client, "check_work_scope", agentapi.CheckScope{Paths: []string{name}, TaskID: task.ID}, &scope)
		if scope.FileConflicts == nil {
			t.Fatal("missing conflict scan")
		}
		return scope.FileConflicts
	}
	if result := check("."); result.Total != 2 || !slices.Equal(result.Pairs, want) {
		t.Fatal("workspace-wide check included unrelated or private files", result)
	}
	if result := check(second); !slices.Equal(result.Pairs, want[1:]) {
		t.Fatal("checking one copy returned other pairs", result)
	}
	if result := check("meeting.txt.bak"); result.Total != 0 {
		t.Fatal("matched an unrelated filename", result)
	}

	const device = "AAAAAAA-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"
	if err := manifest.Write(filepath.Join(d.projectManifestDir(entry), "device-name-"+device+".json"), "Studio"); err != nil {
		t.Fatal(err)
	}
	saved := time.Date(2026, 12, 4, 10, 9, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(workdir, first), saved, saved); err != nil {
		t.Fatal(err)
	}
	var unnamed agentapi.FileComparison
	mcpCall(t, client, "compare_workspace_conflict", want[1], &unnamed)
	if unnamed.ReplacedBy != "" {
		t.Fatal("a device without a name was named", unnamed)
	}
	var comparison agentapi.FileComparison
	mcpCall(t, client, "compare_workspace_conflict", want[0], &comparison)
	if comparison.ReplacedBy != "Studio" || !comparison.CopySavedAt.Equal(saved) || !comparison.OriginalSavedAt.After(saved) {
		t.Fatal("the versions are not told apart", comparison)
	}
	if comparison.Mode != "diff" || len(comparison.Hunks) != 1 || len(comparison.Hunks[0]) != 2 ||
		comparison.Hunks[0][0].Text != "original" || comparison.Hunks[0][1].Text != "copy" {
		t.Fatal(comparison)
	}
	for _, pair := range []agentapi.ConflictPair{
		{Original: "../" + original, Copy: "../" + first},
		{Original: filepath.Join(sibling.Path, original), Copy: filepath.Join(sibling.Path, first)},
		{Original: ".codex/" + original, Copy: ".codex/" + first},
		{Original: original, Copy: original},
	} {
		rejectedTool(t, client, "compare_workspace_conflict", pair)
	}
	route := "/api/v1/projects/" + entry.ID + "/folders/" + folder.ID + "/conflicts/compare_workspace_conflict?workspace="
	taskRequest(t, d, "POST", route+url.QueryEscape(sibling.Path), want[0], 403, nil)
	if err := os.Remove(filepath.Join(workdir, first)); err != nil {
		t.Fatal(err)
	}
	rejectedTool(t, client, "compare_workspace_conflict", want[0])
	d.scanFileConflicts()
	if result := check("."); result.Total != 1 || !slices.Equal(result.Pairs, want[1:]) {
		t.Fatal("resolved conflict still reported", result)
	}
	// A deletion can win over an edit. The copy is then the only version.
	if err := os.Remove(filepath.Join(workdir, original)); err != nil {
		t.Fatal(err)
	}
	d.scanFileConflicts()
	lone := want[1]
	lone.OriginalMissing = true
	if result := check("."); !slices.Equal(result.Pairs, []agentapi.ConflictPair{lone}) {
		t.Fatal("does not say that the original is gone", result)
	}
	if message := rejectedTool(t, client, "compare_workspace_conflict", lone); !strings.Contains(message, "only version") {
		t.Fatal("an agent does not learn that the copy is the only version:", message)
	}

	entry.Project.Folders[0].Path = t.TempDir()
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	rejectedTool(t, client, "compare_workspace_conflict", want[1])
	moved := mcpSession(t, d, entry.Project.Folders[0].Path)
	var scope agentapi.ScopeResult
	mcpCall(t, moved, "check_work_scope", agentapi.CheckScope{Paths: []string{"."}}, &scope)
	if scope.FileConflicts == nil || scope.FileConflicts.Status != conflicts.Pending || scope.FileConflicts.Total != 0 {
		t.Fatal("reused a scan from the previous registration path", scope.FileConflicts)
	}
}

func TestWorkspaceConflictPagesAndPartialScan(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), done: make(chan struct{})}
	entry := registerAgentProject(t, d, "Archive")
	root := entry.Project.Folders[0].Path
	var copies []string
	for i := range conflictPairsPerPage + 2 {
		name := fmt.Sprintf("notes.sync-conflict-20261204-10%04d-AAAAAAA.md", i)
		putFixture(t, filepath.Join(root, name), "saved")
		copies = append(copies, name)
	}
	route := "/api/v1/projects/" + entry.ID + "/folders/" + entry.Project.Folders[0].ID + "/tasks/check_work_scope?workspace=" + url.QueryEscape(root)
	check := func(offset int) *agentapi.ScopeConflicts {
		t.Helper()
		var result agentapi.ScopeResult
		taskRequest(t, d, "POST", route, agentapi.CheckScope{Paths: []string{"notes.md"}, ConflictOffset: offset}, 200, &result)
		if result.FileConflicts == nil {
			t.Fatal("missing scan result")
		}
		return result.FileConflicts
	}
	d.scanFileConflicts()
	first := check(0)
	if first.Status != conflicts.Ready || first.Total != len(copies) || len(first.Pairs) != conflictPairsPerPage || first.NextOffset != conflictPairsPerPage {
		t.Fatal(first)
	}
	last := check(first.NextOffset)
	if last.Total != first.Total || len(last.Pairs) != 2 || last.NextOffset != 0 || last.Pairs[1].Copy != copies[len(copies)-1] {
		t.Fatal(last)
	}
	for i, pair := range append(first.Pairs, last.Pairs...) {
		if pair.Original != "notes.md" || pair.Copy != copies[i] {
			t.Fatal("unstable page order", i, pair)
		}
	}
	if beyond := check(len(copies) + 1); beyond.Total != len(copies) || len(beyond.Pairs) != 0 || beyond.NextOffset != 0 {
		t.Fatal(beyond)
	}
	taskRequest(t, d, "POST", route, agentapi.CheckScope{Paths: []string{"."}, ConflictOffset: -1}, 400, nil)
	close(d.done)
	d.scanFileConflicts()
	if partial := check(0); partial.Status != conflicts.Partial {
		t.Fatal("interrupted scan reported as complete", partial)
	}
}
