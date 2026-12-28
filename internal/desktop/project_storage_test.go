package desktop

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestFailedFolderRollbackStopsEngine(t *testing.T) {
	entry := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Example")
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/rest/system/shutdown" {
			close(done)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	session := &syncSession{projectID: entry.ID, url: server.URL, client: server.Client(), done: done}
	ws := &App{active: &entry, engine: &syncEngine{active: session}}
	cause := errors.New("catalog save failed")
	err := ws.rollbackFolders(cause, entry.Project)
	if !errors.Is(err, cause) || err == cause || ws.active != nil || ws.engine.active != nil || !session.exited() {
		t.Fatalf("expected both errors and a stopped session, got %v", err)
	}
}

func TestReceiveRetryReusesOnlyDirectoriesCreatedByThisSession(t *testing.T) {
	app := &App{store: projects.Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}}
	incoming := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Studio")
	incoming.Project.Folders = []projects.Folder{{ID: incoming.ID + "-01", Name: "Docs"}}
	assign := func() string {
		t.Helper()
		entry := incoming
		if err := app.pendingStorage.Assign(app.store, &entry, nil); err != nil {
			t.Fatal(err)
		}
		return entry.Project.Folders[0].Path
	}
	first := assign()
	if got := assign(); got != first {
		t.Fatalf("retry made a second folder: %q, first %q", got, first)
	}
	if err := os.Rename(first, first+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(first, 0700); err != nil {
		t.Fatal(err)
	}
	if got := assign(); got != first+" (2)" {
		t.Fatalf("retry selected %q after the original directory changed", got)
	}
	projectDir := filepath.Dir(first)
	if err := os.Rename(projectDir, projectDir+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(projectDir, 0700); err != nil {
		t.Fatal(err)
	}
	if got := assign(); filepath.Dir(got) != projectDir+" (2)" {
		t.Fatalf("retry adopted a replacement project directory: %q", got)
	}
}

func TestReceivedRenameRollsBackOnCatalogFailure(t *testing.T) {
	store := projects.Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	entry := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Before")
	if err := store.Save(entry); err != nil {
		t.Fatal(err)
	}
	session := &syncSession{manifestDir: t.TempDir(), role: "guest", project: entry.Project}
	app := &App{store: store, active: &entry, engine: &syncEngine{active: session}}
	if err := session.publishChange("0123456789abcdef01234567", projectChange{Name: "After", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	// The library is still lockable, but the target space no longer exists.
	if err := os.WriteFile(filepath.Join(store.Directory, "spaces.json"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.refreshProject(); !errors.Is(err, projects.ErrSpaceMissing) {
		t.Fatalf("expected save failure, got %v", err)
	}
	if app.active.Label() != "Before" || session.project.Label() != "Before" {
		t.Fatalf("unsaved rename became active: %q, %q", app.active.Label(), session.project.Label())
	}
	if err := os.Remove(filepath.Join(store.Directory, "spaces.json")); err != nil {
		t.Fatal(err)
	}
	if err := app.refreshProject(); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Read(entry.ID)
	if err != nil || stored.Label() != "After" || app.active.Label() != "After" || session.project.Label() != "After" {
		t.Fatalf("retry failed to persist rename: %+v, %v", stored, err)
	}
}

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

	entry := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Design")
	folder := projects.Folder{ID: entry.Project.ID + "-01", Name: "Docs"}
	if err := d.registry().AssignFolderPath(&entry, &folder); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(d.joinRoot, "Default", "Design", "Docs")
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
	entry := makeSpaceTestEntry("a", space.ID, "Design")
	projectDir := filepath.Join(d.joinRoot, "디자인", "Design")
	if path, err := d.ProjectStorage("", space.ID, entry.Label()); err != nil || path != projectDir {
		t.Fatalf("unexpected preview: %q, %v", path, err)
	}
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	folder := projects.Folder{ID: entry.Project.ID + "-01", Name: "문서"}
	if err := d.registry().AssignFolderPath(&entry, &folder); err != nil {
		t.Fatal(err)
	}
	if folder.Path != filepath.Join(projectDir, "문서") {
		t.Fatalf("unexpected managed folder: %s", folder.Path)
	}
	if err := d.registry().AssignFolderPath(&entry, &folder); err == nil {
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

func TestFailedAttemptsLeaveNoDirectories(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	engine := filepath.Join(t.TempDir(), "syncthing.exe")
	putFixture(t, engine, "not a program")
	for range 2 {
		if _, err := d.CreateProjectWithFolders(projects.DefaultSpaceID, "Studio", nil, []string{"Docs"}, engine); err == nil {
			t.Fatal("created a project without an engine")
		}
	}
	storage := filepath.Join(d.joinRoot, "Default", "Studio")
	if path, err := d.ProjectStorage("", projects.DefaultSpaceID, "Studio"); err != nil || path != storage {
		t.Fatalf("the next attempt gets %q, %v", path, err)
	}

	entry := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Studio")
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	fake.failing = "PUT config/folders"
	ws := openFakeSession(t, d, fake, entry)
	// The edit first reads the open project's manifest. Reach the engine
	// only after the directory and its catalog entry have been created.
	if err := os.MkdirAll(ws.engine.active.manifestDir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddProjectFolder(entry.ID, "Docs"); err == nil {
		t.Fatal("added a folder after the engine refused it")
	}
	if requests := fake.sent(); !slices.Contains(requests, fake.failing) {
		t.Fatalf("failed before sending the new folder to the engine: %v", requests)
	}
	if restored, err := d.registry().Read(entry.ID); err != nil || restored.StorageDirectory != "" ||
		len(restored.Project.Folders)+len(restored.PendingFolderAdds)+len(restored.LocalFolders) != 0 {
		t.Fatalf("left a registration behind: %+v, %v", restored, err)
	}
	if _, err := os.Lstat(storage); !os.IsNotExist(err) {
		t.Fatal("left a directory of a folder that was not added", err)
	}
	// The engine also refused the rollback, leaving the project stopped.
	// Adding the folder offline should get the original name.
	state, err := d.AddProjectFolder(entry.ID, "Docs")
	if err != nil || state.Entry == nil || len(state.Entry.Project.Folders) != 1 ||
		state.Entry.Project.Folders[0].Path != filepath.Join(storage, "Docs") {
		t.Fatalf("could not retry the same folder: %+v, %v", state.Entry, err)
	}
}

func TestFolderArrivesAfterStorageWasDeleted(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Studio")
	entry.Role, entry.StorageDirectory = "guest", filepath.Join("Default", "Studio")
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	ws := openFakeSession(t, d, fake, entry)
	session := ws.engine.active
	session.project, session.manifestDir = entry.Project, t.TempDir()
	const changeID = "0123456789abcdef01234567"
	folder := projects.Folder{ID: entry.Project.ID + "-" + changeID, Name: "Textures"}
	if err := session.publishChange(changeID, projectChange{Folder: &folder}); err != nil {
		t.Fatal(err)
	}
	if err := ws.refreshProject(); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(d.joinRoot, "Default", "Studio", "Textures")
	if folders := ws.active.Project.Folders; len(folders) != 1 || folders[0].Path != want {
		t.Fatalf("folders = %+v", folders)
	}
}
