package conflicts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestExcludedTreesAndCachedScanStats(t *testing.T) {
	folder := projects.Folder{ID: "sample", Path: t.TempDir()}
	folders := []projects.Folder{folder}
	write := func(name, contents string) {
		t.Helper()
		file := filepath.Join(folder.Path, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const rules = "/build\n/outputs\n/tools/*/Unity/Library\n"
	write(".stignore", rules)
	for _, dir := range []string{
		"build", "outputs/run", ".git", ".godot", "tools/example/Unity/Library/cache",
		"tools/example/Unity/Packages/Editor/Library", "src/build", "tests",
	} {
		write(dir+"/"+copyName, "copy")
	}
	initial := Scan(folders, nil)
	physical := initial.byFolder[folder.ID].physical
	stats := initial.StatsForFolder(folder, physical)
	if stats == nil || stats.FullScans != 1 || stats.Previous != nil || stats.Latest.Status != Ready ||
		stats.Latest.Rules != "loaded" || stats.Latest.Skipped != 5 || stats.Latest.ByRule != 3 || stats.Latest.Directories != 10 ||
		stats.Latest.Entries != 18 || stats.Latest.FinishedAt.IsZero() || len(initial.Files) != 3 {
		t.Fatalf("unexpected first scan: %+v, files %v", stats, initial.Files)
	}
	want := ScanTree{Path: "tools", Entries: 7, BusiestDir: "tools/example/Unity", BusiestEntries: 2}
	if len(stats.LargestTrees) != 3 || stats.LargestTrees[0] != want {
		t.Fatalf("unexpected shared directory counts: %v", stats.LargestTrees)
	}
	stats.LargestTrees[0].Path = "changed by caller"
	if initial.StatsForFolder(folder, physical).LargestTrees[0] != want || initial.StatsForFolder(folder, "another") != nil {
		t.Fatal("shared mutable statistics or exposed a previous registration")
	}

	var hints Changes
	hints.Note(folder.ID, "outputs/run/"+copyName)
	hints.Note(folder.ID, "tools/example/Unity/Library/cache/"+copyName)
	hints.Note(folder.ID, "tests/"+copyName)
	next, ok := initial.Refresh(folders, hints, nil)
	after := next.StatsForFolder(folder, physical)
	if !ok || after == nil || after.TargetedDirectories != 1 || after.TargetedEntries != 1 ||
		after.Latest != stats.Latest || len(next.Files) != 3 || initial.StatsForFolder(folder, physical).TargetedEntries != 0 {
		t.Fatalf("targeted refresh descended into an excluded tree or changed the baseline: %+v", after)
	}

	// An explicit exception makes a previously skipped copy visible again.
	write(".stignore", "!/outputs/run\n"+rules)
	again := next.Rescan(folders, nil)
	last := again.StatsForFolder(folder, physical)
	if last == nil || last.FullScans != 2 || last.Previous == nil || *last.Previous != stats.Latest ||
		last.Latest.Skipped != 4 || last.Latest.ByRule != 2 || last.Latest.Entries != 20 || last.TargetedEntries != 1 ||
		!again.Files.ContainsPath(filepath.Join(folder.Path, "outputs", "run", copyName)) {
		t.Fatalf("lost the previous counts or exception: %+v", last)
	}
}

func TestScanStatsFallBackAndBoundNames(t *testing.T) {
	folder := projects.Folder{ID: "sample", Path: t.TempDir()}
	folders := []projects.Folder{folder}
	for _, dir := range []string{"a", "b", "c", "d", "e", "f", "outputs"} {
		if err := os.Mkdir(filepath.Join(folder.Path, dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder.Path, dir, copyName), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	scan := Scan(folders, nil)
	physical := scan.byFolder[folder.ID].physical
	first := scan.StatsForFolder(folder, physical)
	if first == nil || first.Latest.Rules != "missing" || len(first.LargestTrees) != 5 ||
		first.LargestTrees[0].Path != "a" || first.LargestTrees[4].Path != "e" || len(scan.Files) != 7 {
		t.Fatalf("missing rules or unbounded statistics: %+v", first)
	}
	if err := os.WriteFile(filepath.Join(folder.Path, ".stignore"), []byte("/outputs\n\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	scan = scan.Rescan(folders, nil)
	if scan.StatsForFolder(folder, physical).Latest.Rules != "unreadable" || len(scan.Files) != 7 {
		t.Fatal("invalid rules hid a conflict")
	}
	done := make(chan struct{})
	close(done)
	partial := scan.Rescan(folders, done).StatsForFolder(folder, physical)
	if partial == nil || partial.Latest.Status != Partial || partial.Previous == nil || partial.Previous.Status != Ready {
		t.Fatal("an interrupted scan looked complete or erased its baseline")
	}
	folders[0].Path = t.TempDir()
	moved := scan.Rescan(folders, nil)
	stats := moved.StatsForFolder(folders[0], moved.byFolder[folder.ID].physical)
	if stats == nil || stats.Previous != nil || stats.FullScans != 1 || len(stats.LargestTrees) != 0 {
		t.Fatal("kept statistics after the registration moved")
	}
}
