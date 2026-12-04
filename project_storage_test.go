package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultSpaceUsesDefaultNameForDisplayAndStorage(t *testing.T) {
	d := &Desktop{library: t.TempDir(), joinRoot: t.TempDir()}
	list, err := d.Projects()
	if err != nil || len(list.Spaces) != 1 || list.Spaces[0] != (ProjectSpace{ID: defaultSpaceID, Name: "Default"}) {
		t.Fatalf("unexpected initial spaces: %+v, %v", list.Spaces, err)
	}

	entry := makeSpaceTestEntry("a", defaultSpaceID, "BlueBird")
	folder := ProjectFolder{ID: entry.Project.ID + "-01", Name: "Docs"}
	if err := d.registry().setManagedFolderPath(&entry, &folder, false); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(d.joinRoot, "Default", "BlueBird", "Docs")
	if folder.Path != want {
		t.Fatalf("managed folder = %q, want %q", folder.Path, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("managed directory %q was not created: %v", want, err)
	}
}

func TestManagedFoldersUseSpaceAndProjectDirectory(t *testing.T) {
	base := t.TempDir()
	d := &Desktop{library: t.TempDir(), joinRoot: filepath.Join(base, "documents"), root: filepath.Join(base, "config", "profiles")}
	space, err := d.SaveProjectSpace("", "디자인")
	if err != nil {
		t.Fatal(err)
	}
	entry := makeSpaceTestEntry("a", space.ID, "BlueBird")
	projectDir := filepath.Join(d.joinRoot, "디자인", "BlueBird")
	if path, err := d.ProjectStorage("", space.ID, entry.displayName()); err != nil || path != projectDir {
		t.Fatalf("unexpected preview: %q, %v", path, err)
	}
	if err := d.registry().saveEntry(entry); err != nil {
		t.Fatal(err)
	}
	folder := ProjectFolder{ID: entry.Project.ID + "-01", Name: "문서"}
	if err := d.registry().setManagedFolderPath(&entry, &folder, false); err != nil {
		t.Fatal(err)
	}
	if folder.Path != filepath.Join(projectDir, "문서") {
		t.Fatalf("unexpected managed folder: %s", folder.Path)
	}
	if err := d.registry().setManagedFolderPath(&entry, &folder, false); err == nil {
		t.Fatal("reused an existing folder without explicitly linking it")
	}
	if err := os.WriteFile(filepath.Join(folder.Path, "notes.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	entry.Project.Folders = []ProjectFolder{{ID: folder.ID, Name: folder.Name}, {ID: entry.Project.ID + "-02", Name: "자료"}}
	if err := d.registry().assignReceivedFolders(&entry, []ProjectFolder{folder}); err != nil {
		t.Fatal(err)
	}
	if entry.Project.Folders[0].Path != folder.Path || filepath.Dir(entry.Project.Folders[1].Path) != projectDir {
		t.Fatalf("unexpected received folders: %+v", entry.Project.Folders)
	}
}

func TestStorageComponentsEscapeWindowsPathNames(t *testing.T) {
	for original, want := range map[string]string{
		"BlueBird": "BlueBird", "기본": "기본", "..": "%2E%2E", "A/B": "A%2FB", "NUL.txt": "%4EUL.txt",
	} {
		if got := storageComponent(original); got != want || !validStorageComponent(got) {
			t.Errorf("storageComponent(%q) = %q, want %q", original, got, want)
		}
	}
}
