package conflicts

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func TestChangesOnlyQueueReviewableCopies(t *testing.T) {
	var changes Changes
	for _, name := range []string{
		"notes.txt", "notes.sync-conflict-README.txt", "../" + copyName, "/" + copyName,
		".git/" + copyName, "nested/.CoDeX/" + copyName, ".godot/" + copyName,
		copyName + "/unrelated.txt", "a/../" + copyName,
	} {
		changes.Note("a", name)
	}
	if len(changes) != 0 {
		t.Fatalf("queued unrelated or private paths: %v", changes)
	}
	for range maxChangedDirectories + 1 {
		changes.Note("a", copyName)
		changes.Note("b", filepath.Join("one", "two", copyName))
	}
	if len(changes) != 2 || !changes["a"]["."] || !changes["b"]["one/two"] {
		t.Fatalf("did not group directories by folder: %v", changes)
	}
}

func TestChangesOverflowAndRecovery(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	folders := []projects.Folder{{ID: "a", Path: a}, {ID: "b", Path: b}}
	before := Scan(folders, nil)
	for _, folder := range folders {
		if err := os.WriteFile(filepath.Join(folder.Path, copyName), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var changes Changes
	for i := range maxChangedDirectories + 2 {
		changes.Note("a", strconv.Itoa(i)+"/"+copyName)
	}
	if dirs, ok := changes["a"]; !ok || dirs != nil {
		t.Fatal("overflow should request a safety scan for the affected folder")
	}
	after, ok := before.Refresh(folders, changes, nil)
	if !ok || len(after.Files) != 1 || !after.Files.ContainsPath(filepath.Join(a, copyName)) || len(before.Files) != 0 {
		t.Fatalf("overflow scanned the wrong folders: %v", after.Files)
	}
	changes = nil
	changes.Note("b", copyName)
	after, ok = after.Refresh(folders, changes, nil)
	if !ok || len(after.Files) != 2 {
		t.Fatalf("lost the first folder or the batch after overflow: %v", after.Files)
	}
}

func TestRefreshAfterRootReturns(t *testing.T) {
	root := filepath.Join(t.TempDir(), "offline")
	folders := []projects.Folder{{ID: "a", Path: root}}
	snapshot := Scan(folders, nil)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, copyName), nil, 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, ok := snapshot.Refresh(folders, nil, nil)
	if !ok || len(snapshot.Files) != 1 {
		t.Fatalf("did not scan the returning folder: %v", snapshot.Files)
	}
}

func TestRefreshFollowsOnlyTheRegisteredLink(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "share")
	testlink.Directory(t, link, first)
	folders := []projects.Folder{{ID: "a", Path: link}}
	before := Scan(folders, nil)
	if err := os.WriteFile(filepath.Join(second, copyName), nil, 0600); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, filepath.Join(first, "nested"), second)
	var changes Changes
	changes.Note("a", "nested/"+copyName)
	after, ok := before.Refresh(folders, changes, nil)
	if !ok || len(after.Files) != 0 {
		t.Fatalf("followed a link inside a share: %v", after.Files)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, link, second)
	after, ok = after.Refresh(folders, nil, nil)
	if !ok || !after.Files.ContainsPath(filepath.Join(link, copyName)) {
		t.Fatalf("missed a retargeted root: %v", after.Files)
	}
}

func TestInventoryAndRefreshReadEveryChunk(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	folders := []projects.Folder{{ID: "a", Path: a}, {ID: "b", Path: b}}
	for i := 299; i >= 0; i-- {
		name := fmt.Sprintf("%03d-%s", i, copyName)
		if err := os.WriteFile(filepath.Join(a, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	first := Scan(folders[:1], nil)
	if len(first.Files) != 300 || filepath.Base(first.Files[299].Original) != "299-notes.txt" {
		t.Fatalf("incomplete or unordered inventory: %d", len(first.Files))
	}
	for _, dir := range []string{a, b} {
		if err := os.WriteFile(filepath.Join(dir, copyName), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Adding a second registration must not rescan the first one.
	second, ok := first.Refresh(folders, nil, nil)
	if !ok || len(second.Files) != 301 || !second.Files.ContainsPath(filepath.Join(b, copyName)) {
		t.Fatal("registration change scanned the wrong directory")
	}
	var batch Changes
	batch.Note("a", copyName)
	third, ok := second.Refresh(folders[:1], batch, nil)
	if !ok || len(third.Files) != 301 || !third.Files.ContainsPath(filepath.Join(a, copyName)) || third.Files.ContainsPath(filepath.Join(b, copyName)) {
		t.Fatal("did not finish refresh or kept a removed registration")
	}
}
