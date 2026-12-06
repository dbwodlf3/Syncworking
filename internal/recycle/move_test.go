package recycle

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecycleLockedBranchAndRetry(t *testing.T) {
	base, bin := t.TempDir(), t.TempDir()
	root := filepath.Join(base, "project")
	refs := filepath.Join(root, ".git", "refs")
	leaf := filepath.Join(refs, "heads")
	if err := os.MkdirAll(leaf, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leaf, "main"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(base, "another-project")
	if err := os.WriteFile(sibling, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	id := func(string) (string, error) { return "identity", nil }
	watched := map[string]bool{leaf: true, refs: true}
	frozen := true
	send := func(path string) error {
		if path == refs && frozen {
			return errInUse
		}
		if path == root || path == filepath.Dir(refs) || path == refs {
			for child := range watched {
				if rel, _ := filepath.Rel(path, child); rel != "." && filepath.IsLocal(rel) {
					return os.ErrPermission
				}
			}
		}
		if err := os.Rename(path, filepath.Join(bin, filepath.Base(path))); err != nil {
			return err
		}
		delete(watched, path)
		return nil
	}
	users := func(path string) []string {
		if watched[path] {
			return []string{"Editor.exe"}
		}
		return nil
	}
	first := move(root, "identity", id, send, users)
	if first.Moved != 1 || first.BlockedPath != refs || len(first.Apps) != 1 {
		t.Fatalf("partial result %+v", first)
	}
	frozen = false
	second := move(root, "identity", id, send, users)
	if second.BlockedPath != "" || second.Moved == 0 {
		t.Fatalf("retry result %+v", second)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("project still present: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(bin, "heads", "main")); err != nil || string(got) != "original" {
		t.Fatal(got, err)
	}
	if got, err := os.ReadFile(sibling); err != nil || string(got) != "keep" {
		t.Fatal(got, err)
	}
}

func TestRecycleRefusesReplacementAndUnavailableBin(t *testing.T) {
	root := t.TempDir()
	calls := 0
	send := func(string) error { calls++; return errors.New("bin unavailable") }
	id := func(string) (string, error) { return "new", nil }
	users := func(string) []string { return nil }
	if r := move(root, "old", id, send, users); r.BlockedPath != root || calls != 0 {
		t.Fatal(r, calls)
	}
	if r := move(root, "new", id, send, users); r.BlockedPath != root || calls != 1 {
		t.Fatal(r, calls)
	}
}
