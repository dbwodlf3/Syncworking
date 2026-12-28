package conflicts

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const copyName = "notes.sync-conflict-20260102-030405-ABCDEFG.txt"

func TestConflictMarkerInExtension(t *testing.T) {
	const name = "notes.sync-conflict-20260102-030405-ABCDEFG.sync-conflict-"
	if got := ReplacedBy(name); got != "ABCDEFG" {
		t.Fatalf("device ID = %q", got)
	}
	dir := t.TempDir()
	copies := make(map[string][]string)
	collectCopies(copies, dir, []string{name, copyName})
	files := fileList(copies)
	if !files.ContainsPair(filepath.Join(dir, "notes.sync-conflict-"), filepath.Join(dir, name)) ||
		!files.ContainsPair(filepath.Join(dir, "notes.txt"), filepath.Join(dir, copyName)) {
		t.Fatal("lost a filename extension", copies)
	}
}

func TestScanAndRefreshFollowChanges(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string) {
		t.Helper()
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var snapshot Snapshot
	var changes Changes
	folder := projects.Folder{ID: "folder", Path: root}
	check := func(step string, want ...string) {
		t.Helper()
		var ok bool
		if snapshot.byFolder == nil {
			snapshot = Scan([]projects.Folder{folder}, nil)
		} else if snapshot, ok = snapshot.Refresh([]projects.Folder{folder}, changes, nil); !ok {
			t.Fatalf("%s: could not refresh the registered folder", step)
		}
		changes = nil
		files, status := snapshot.ForFolder(folder, root)
		var got []string
		for _, file := range files {
			if _, err := os.Lstat(file.Original); errors.Is(err, fs.ErrNotExist) != file.Missing {
				t.Errorf("%s: %s is missing: %t", step, file.Original, file.Missing)
			}
			for _, name := range file.Copies {
				relative, err := filepath.Rel(root, name)
				if err != nil || filepath.Join(filepath.Dir(name), "notes.txt") != file.Original {
					t.Fatal(file, err)
				}
				got = append(got, filepath.ToSlash(relative))
			}
		}
		if status != Ready || !slices.Equal(got, want) {
			t.Fatalf("%s: %s %q, want %q", step, status, got, want)
		}
	}
	put("a/b/notes.txt")
	put("c/notes.txt")
	put(".git/" + copyName)
	check("no copies")
	put("a/b/" + copyName)
	changes.Note(folder.ID, "a/b/"+copyName)
	check("a copy in a known directory", "a/b/"+copyName)
	put("new/deep/" + copyName)
	check("no scan of unreported directories", "a/b/"+copyName)
	changes.Note(folder.ID, "new/deep/"+copyName)
	check("a copy in a new directory", "a/b/"+copyName, "new/deep/"+copyName)
	check("nothing changed", "a/b/"+copyName, "new/deep/"+copyName)
	put("new/deep/notes.txt")
	if snapshot.Files[1].current() {
		t.Error("did not notice that an original has come back")
	}
	check("an original has come back", "a/b/"+copyName, "new/deep/"+copyName)
	if err := os.Remove(filepath.Join(root, "a", "b", copyName)); err != nil {
		t.Fatal(err)
	}
	check("a copy was removed", "new/deep/"+copyName)
	if err := os.RemoveAll(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	check("a directory was removed")

	// A second change can leave the time of the first one.
	put("c/other.txt")
	// The first change counts as a recent one, however slow this PC is.
	if err := os.Chtimes(filepath.Join(root, "c"), time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "c"))
	if err != nil {
		t.Fatal(err)
	}
	check("a directory that has just changed")
	put("c/" + copyName)
	if err := os.Chtimes(filepath.Join(root, "c"), time.Time{}, info.ModTime()); err != nil {
		t.Fatal(err)
	}
	changes.Note(folder.ID, "c/"+copyName)
	check("another change at the same time", "c/"+copyName)
	if err := os.Remove(filepath.Join(root, "c", copyName)); err != nil {
		t.Fatal(err)
	}

	// A file system that does not record changes in directories.
	unrecorded := func(directory string, change func()) {
		t.Helper()
		info, err := os.Stat(filepath.Join(root, directory))
		if err != nil {
			t.Fatal(err)
		}
		change()
		if err := os.Chtimes(filepath.Join(root, directory), time.Time{}, info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	put("old/notes.txt")
	check("before an unrecorded change")
	unrecorded("c", func() { put("c/" + copyName) })
	check("an unrecorded change")
	snapshot = Scan([]projects.Folder{folder}, nil)
	check("a safety pass over everything", "c/"+copyName)
	unrecorded("c", func() {
		if err := os.Remove(filepath.Join(root, "c", copyName)); err != nil {
			t.Fatal(err)
		}
	})
	check("a copy was removed without a record")
	unrecorded(".", func() {
		if err := os.RemoveAll(filepath.Join(root, "old")); err != nil {
			t.Fatal(err)
		}
	})
	check("a directory was removed without a record")
}
