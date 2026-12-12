package projects

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorageComponentsEscapeWindowsPathNames(t *testing.T) {
	for original, want := range map[string]string{
		"Design": "Design", "기본": "기본", "..": "%2E%2E", "A/B": "A%2FB", "NUL.txt": "%4EUL.txt",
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
		if err := store.AssignFolderPath(&entry, &folder, false); err == nil {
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
	existing := filepath.Join(parent, "Assets-02")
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
