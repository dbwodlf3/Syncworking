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

func TestRescanFollowsChanges(t *testing.T) {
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
	// Directories that changed a moment ago are always read again.
	settle := func() {
		t.Helper()
		if err := filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			return os.Chtimes(name, time.Time{}, time.Now().Add(-time.Hour))
		}); err != nil {
			t.Fatal(err)
		}
	}
	var snapshot Snapshot
	folder := projects.Folder{ID: "folder", Path: root}
	complete := false
	check := func(step string, want ...string) {
		t.Helper()
		snapshot, complete = snapshot.Rescan([]projects.Folder{folder}, nil)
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
	settle()
	check("no copies")
	if !complete {
		t.Error("the first scan has not read everything")
	}
	put("a/b/" + copyName)
	check("a copy in a known directory", "a/b/"+copyName)
	if complete {
		t.Error("the second scan has read everything")
	}
	settle()
	put("new/deep/" + copyName)
	check("a copy in a new directory", "a/b/"+copyName, "new/deep/"+copyName)
	settle()
	check("nothing changed", "a/b/"+copyName, "new/deep/"+copyName)
	put("new/deep/notes.txt")
	if snapshot.Fits([]projects.Folder{folder}) {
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
	settle()
	check("before an unrecorded change")
	unrecorded("c", func() { put("c/" + copyName) })
	check("an unrecorded change")
	start := time.Now()
	snapshot.nextFull = start
	check("a pass over everything", "c/"+copyName)
	if took, next := time.Since(start), snapshot.nextFull.Sub(start); next < time.Minute || next > took+max(time.Minute, 100*took) {
		t.Fatalf("the next one starts after %v", next)
	}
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
