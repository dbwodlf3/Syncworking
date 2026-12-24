package projects

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func TestStorageComponentsEscapeWindowsPathNames(t *testing.T) {
	for original, want := range map[string]string{
		"Design": "Design", "기본": "기본", "..": "_%2E%2E", "A/B": "A%2FB", "NUL.txt": "%4EUL.txt",
		".git": "_.git", " .GIT ": "_.GIT", ".NET tools": "_.NET tools", ".": "_%2E", "v1.0": "v1.0",
		" Node_modules": "_Node_modules", "node_modules 2": "node_modules 2",
	} {
		if got := storageComponent(original); got != want || !validStorageComponent(got) {
			t.Errorf("storageComponent(%q) = %q, want %q", original, got, want)
		}
	}
}

func TestHostFolderPreflightDoesNotCreateStorage(t *testing.T) {
	parent := t.TempDir()
	store := Store{Directory: t.TempDir(), FolderRoot: filepath.Join(parent, "managed")}
	for _, tc := range []struct {
		name            string
		linked, managed []string
	}{
		{"duplicate", nil, []string{"Assets", " assets "}},
		{"inside linked folder", []string{parent}, []string{"Documents"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.PrepareHostProject(DefaultSpaceID, "Studio", tc.linked, tc.managed); err == nil {
				t.Fatal("accepted incompatible folder list")
			}
			if _, err := os.Lstat(store.FolderRoot); !os.IsNotExist(err) {
				t.Fatal("failed preflight created storage", err)
			}
		})
	}
}

func TestExistingStorageRejectsAnOverlappingLinkedParentBeforeCreation(t *testing.T) {
	store := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	entry := makeSpaceTestEntry("a", DefaultSpaceID, "Studio")
	entry.StorageDirectory = filepath.Join("Default", "Studio")
	container := filepath.Join(store.FolderRoot, entry.StorageDirectory)
	if err := os.MkdirAll(container, 0700); err != nil {
		t.Fatal(err)
	}
	for _, linked := range []string{container, filepath.Dir(container)} {
		entry.Project.Folders = []Folder{{ID: entry.ID + "-01", Name: "Linked", Path: linked}}
		folder := Folder{ID: entry.ID + "-02", Name: "Assets"}
		if err := store.AssignFolderPath(&entry, &folder); err == nil {
			t.Fatal("accepted a managed addition inside a linked share")
		}
		if items, err := os.ReadDir(container); err != nil || len(items) != 0 {
			t.Fatalf("rejected addition modified the linked share: %v, %v", items, err)
		}
	}
}

func TestReceivedFolderDoesNotAdoptUnregisteredFiles(t *testing.T) {
	store := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	entry, err := store.PrepareHostProject(DefaultSpaceID, "Studio", nil, []string{"Work"})
	if err != nil {
		t.Fatal(err)
	}
	previous := entry.Project.Folders
	parent := filepath.Dir(previous[0].Path)
	existing := filepath.Join(parent, "Assets")
	if err := os.Mkdir(existing, 0700); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(existing, "notes.txt")
	if err := os.WriteFile(notes, []byte("local only"), 0600); err != nil {
		t.Fatal(err)
	}
	remote := entry.Project.ForSharing()
	remote.Folders = append(remote.Folders, Folder{ID: entry.Project.ID + "-02", Name: "Assets", Path: existing})
	entry.Project = remote
	if err := store.AssignReceivedFolders(&entry, previous); err != nil {
		t.Fatal(err)
	}
	if entry.Project.Folders[0] != previous[0] || entry.Project.Folders[1].Path != existing+" (2)" {
		t.Fatalf("unexpected folder assignments: %+v", entry.Project.Folders)
	}
	if contents, err := os.ReadDir(entry.Project.Folders[1].Path); err != nil || len(contents) != 0 {
		t.Fatal("new share did not start empty", contents, err)
	}
	if data, err := os.ReadFile(notes); err != nil || string(data) != "local only" {
		t.Fatal("unrelated local files changed", err)
	}
	if remote.Folders[0].Path != "" || remote.Folders[1].Path != existing {
		t.Fatal("the remote description was mutated")
	}
}

func TestDeletedStorageIsCreatedAgain(t *testing.T) {
	store := Store{Directory: t.TempDir(), FolderRoot: filepath.Join(t.TempDir(), "managed")}
	entry := makeSpaceTestEntry("a", DefaultSpaceID, "Studio")
	entry.StorageDirectory = filepath.Join("Default", "Studio")
	want := filepath.Join(store.FolderRoot, entry.StorageDirectory, "Docs")
	folder := Folder{ID: entry.ID + "-01", Name: "Docs"}
	for _, missing := range []string{store.FolderRoot, filepath.Dir(filepath.Dir(want)), filepath.Dir(want)} {
		if err := os.RemoveAll(missing); err != nil {
			t.Fatal(err)
		}
		if err := store.AssignFolderPath(&entry, &folder); err != nil || folder.Path != want {
			t.Fatalf("without %s: %q, %v", missing, folder.Path, err)
		}
	}
	// A link at that place could lead into another folder.
	if err := os.RemoveAll(filepath.Dir(want)); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	testlink.Directory(t, filepath.Dir(want), elsewhere)
	if err := store.AssignFolderPath(&entry, &folder); err == nil {
		t.Fatal("created a folder behind a link")
	}
	if items, err := os.ReadDir(elsewhere); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}

func TestFailedChangeFreesItsNames(t *testing.T) {
	store := Store{Directory: t.TempDir(), FolderRoot: filepath.Join(t.TempDir(), "managed")}
	prepare := func() Entry {
		t.Helper()
		entry, err := store.PrepareHostProject(DefaultSpaceID, "Studio", nil, []string{"Docs", "Media"})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	entry := prepare()
	docs, media := entry.Project.Folders[0].Path, entry.Project.Folders[1].Path
	if filepath.Base(filepath.Dir(docs)) != "Studio" {
		t.Fatal(docs)
	}
	// Sharing adds these before the change can fail.
	if err := os.WriteFile(filepath.Join(docs, ".stignore"), []byte("*.tmp"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(docs, ".stfolder", "marker"), 0700); err != nil {
		t.Fatal(err)
	}
	store.DiscardFolders(entry, entry.Project.Folders)
	if _, err := os.Lstat(filepath.Join(store.FolderRoot, "Default")); !os.IsNotExist(err) {
		t.Fatal("left directories behind", err)
	}
	if again := prepare(); again.Project.Folders[0].Path != docs {
		t.Fatalf("the next attempt used %q", again.Project.Folders[0].Path)
	}
	notes := filepath.Join(media, "notes.txt")
	if err := os.WriteFile(notes, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	store.DiscardFolders(entry, entry.Project.Folders)
	if data, err := os.ReadFile(notes); err != nil || string(data) != "keep" {
		t.Fatal("removed a directory with files", err)
	}
	if _, err := os.Lstat(docs); !os.IsNotExist(err) {
		t.Fatal("kept an empty directory", err)
	}
}

func TestMalformedReceiveDoesNotCreateFoldersOrRetainRemotePaths(t *testing.T) {
	store := Store{Directory: t.TempDir(), FolderRoot: filepath.Join(t.TempDir(), "managed")}
	entry := makeSpaceTestEntry("a", DefaultSpaceID, "Work")
	entry.Project.Folders = []Folder{
		{ID: entry.ID + "-01", Name: "Docs", Path: t.TempDir()},
		{ID: entry.ID + "-01", Name: "Music", Path: t.TempDir()},
	}
	if err := store.AssignReceivedFolders(&entry, nil); err == nil {
		t.Fatal("duplicate folder IDs accepted")
	}
	for _, folder := range entry.Project.Folders {
		if folder.Path != "" {
			t.Fatalf("kept a peer's local path: %+v", folder)
		}
	}
	if _, err := os.Lstat(store.FolderRoot); !os.IsNotExist(err) {
		t.Fatal("invalid receive created storage", err)
	}
}
