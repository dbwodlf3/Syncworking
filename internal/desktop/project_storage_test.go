package desktop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestDraftFolderLocationsBeforeCreation(t *testing.T) {
	base := t.TempDir()
	d := &Desktop{library: t.TempDir(), joinRoot: filepath.Join(base, "Syncworking")}
	space := filepath.Join(d.joinRoot, "Default")
	names := []string{"자료/원본", "CON"}
	preview, err := d.PreviewProjectFolders(projects.DefaultSpaceID, "", names)
	if err != nil || preview.Directory != space || len(preview.Paths) != 0 {
		t.Fatalf("unnamed project preview = %+v, %v", preview, err)
	}
	if got, err := folderToOpen(preview.Directory, true); err != nil || got != base {
		t.Fatalf("first-run location = %q, %v", got, err)
	}
	if _, err := os.Stat(d.joinRoot); !os.IsNotExist(err) {
		t.Fatalf("preview created a storage directory: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(space, "Studio"), 0700); err != nil {
		t.Fatal(err)
	}
	preview, err = d.PreviewProjectFolders(projects.DefaultSpaceID, "Studio", names)
	if err != nil || preview.Directory != filepath.Join(space, "Studio (2)") {
		t.Fatalf("preview beside existing directory = %+v, %v", preview, err)
	}
	path := preview.Paths[names[0]]
	if got, err := folderToOpen(path, true); err != nil || got != space {
		t.Fatalf("planned folder location = %q, %v", got, err)
	}
	if _, err := folderToOpen(path, false); err == nil {
		t.Fatal("opened a parent for a missing linked folder")
	}
	entry, err := d.registry().PrepareHostProject(projects.DefaultSpaceID, "Studio", nil, names)
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range entry.Project.Folders {
		if folder.Path != preview.Paths[folder.Name] {
			t.Errorf("%s preview = %q, created at %q", folder.Name, preview.Paths[folder.Name], folder.Path)
		}
		if got, err := folderToOpen(folder.Path, false); err != nil || got != folder.Path {
			t.Errorf("existing folder location = %q, %v", got, err)
		}
	}
}

func TestFolderToOpenRequiresDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "document.txt")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, "", "."} {
		for _, allowParent := range []bool{false, true} {
			if got, err := folderToOpen(path, allowParent); err == nil {
				t.Errorf("accepted %q as %q (allowParent=%t)", path, got, allowParent)
			}
		}
	}
}

func TestDefaultSpaceUsesDefaultNameForDisplayAndStorage(t *testing.T) {
	d := &Desktop{library: t.TempDir(), joinRoot: t.TempDir()}
	list, err := d.Projects()
	if err != nil || len(list.Spaces) != 1 || list.Spaces[0] != (projects.Space{ID: projects.DefaultSpaceID, Name: "Default"}) {
		t.Fatalf("unexpected initial spaces: %+v, %v", list.Spaces, err)
	}

	entry := makeSpaceTestEntry("a", projects.DefaultSpaceID, "BlueBird")
	folder := projects.Folder{ID: entry.Project.ID + "-01", Name: "Docs"}
	if err := d.registry().AssignFolderPath(&entry, &folder, false); err != nil {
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
	if path, err := d.ProjectStorage("", space.ID, entry.Label()); err != nil || path != projectDir {
		t.Fatalf("unexpected preview: %q, %v", path, err)
	}
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	folder := projects.Folder{ID: entry.Project.ID + "-01", Name: "문서"}
	if err := d.registry().AssignFolderPath(&entry, &folder, false); err != nil {
		t.Fatal(err)
	}
	if folder.Path != filepath.Join(projectDir, "문서") {
		t.Fatalf("unexpected managed folder: %s", folder.Path)
	}
	if err := d.registry().AssignFolderPath(&entry, &folder, false); err == nil {
		t.Fatal("reused an existing folder without explicitly linking it")
	}
	if err := os.WriteFile(filepath.Join(folder.Path, "notes.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	entry.Project.Folders = []projects.Folder{{ID: folder.ID, Name: folder.Name}, {ID: entry.Project.ID + "-02", Name: "자료"}}
	if err := d.registry().AssignReceivedFolders(&entry, []projects.Folder{folder}); err != nil {
		t.Fatal(err)
	}
	if entry.Project.Folders[0].Path != folder.Path || filepath.Dir(entry.Project.Folders[1].Path) != projectDir {
		t.Fatalf("unexpected received folders: %+v", entry.Project.Folders)
	}
}
