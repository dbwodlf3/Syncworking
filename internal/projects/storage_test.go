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
	var plan PendingStorage
	prepare := func() Entry {
		t.Helper()
		entry, err := plan.PrepareHostProject(store, DefaultSpaceID, "Studio", nil, []string{"Docs", "Media"})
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
	if err := os.WriteFile(filepath.Join(docs, ".stfolder", "syncthing-folder-abcdef.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	plan.Discard(store)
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
	plan.Discard(store)
	if data, err := os.ReadFile(notes); err != nil || string(data) != "keep" {
		t.Fatal("removed a directory with files", err)
	}
	if _, err := os.Lstat(docs); !os.IsNotExist(err) {
		t.Fatal("kept an empty directory", err)
	}
}

func TestDiscardKeepsReplacedStorage(t *testing.T) {
	for _, mode := range []string{"receive", "create", "add"} {
		for _, replace := range []string{"project", "folder", "linked folder"} {
			t.Run(mode+"/"+replace, func(t *testing.T) {
				store := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
				entry := makeSpaceTestEntry("a", DefaultSpaceID, "Work")
				entry.Project.Folders = []Folder{{ID: entry.ID + "-01", Name: "Docs"}}
				var plan PendingStorage
				var err error
				switch mode {
				case "receive":
					err = plan.Assign(store, &entry, nil)
				case "create":
					entry, err = plan.PrepareHostProject(store, DefaultSpaceID, "Work", nil, []string{"Docs"})
				case "add":
					err = plan.AddFolder(store, &entry, &entry.Project.Folders[0])
				}
				if err != nil {
					t.Fatal(err)
				}
				dir := entry.Project.Folders[0].Path
				moved := dir
				if replace == "project" {
					moved = filepath.Dir(dir)
				}
				if err := os.Rename(moved, moved+"-old"); err != nil {
					t.Fatal(err)
				}
				if replace == "linked folder" {
					target := t.TempDir()
					testlink.Directory(t, dir, target)
					dir = target
				} else if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				settings := filepath.Join(dir, ".stignore")
				if err := os.WriteFile(settings, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				plan.Discard(store)
				if data, err := os.ReadFile(settings); err != nil || string(data) != "keep" {
					t.Fatalf("removed another folder's settings: %q, %v", data, err)
				}
			})
		}
	}
}

func TestDiscardKeepsExistingContainers(t *testing.T) {
	for _, existing := range []string{"space", "project"} {
		t.Run(existing, func(t *testing.T) {
			store := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
			entry := makeSpaceTestEntry("a", DefaultSpaceID, "Work")
			dir := filepath.Join(store.FolderRoot, "Default")
			if existing == "project" {
				entry.StorageDirectory = filepath.Join("Default", "Work")
				dir = filepath.Join(dir, "Work")
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			var plan PendingStorage
			folder := Folder{ID: entry.ID + "-01", Name: "Docs"}
			if err := plan.AddFolder(store, &entry, &folder); err != nil {
				t.Fatal(err)
			}
			plan.Discard(store)
			if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
				t.Fatalf("changed a preexisting directory: %v, %v", left, err)
			}
		})
	}
}

func TestFailedCreationLeavesUnexpectedContents(t *testing.T) {
	for _, name := range []string{".stfolder", ".stignore"} {
		t.Run(name, func(t *testing.T) {
			store := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
			var plan PendingStorage
			entry, err := plan.PrepareHostProject(store, DefaultSpaceID, "Studio", nil, []string{"Docs"})
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(entry.Project.Folders[0].Path, name)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			notes := filepath.Join(dir, "syncthing-folder-notes.txt")
			if err := os.WriteFile(notes, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			plan.Discard(store)
			if data, err := os.ReadFile(notes); err != nil || string(data) != "keep" {
				t.Fatalf("removed unexpected content: %q, %v", data, err)
			}
		})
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
