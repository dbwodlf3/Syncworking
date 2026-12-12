package desktop

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func removalFixture(t *testing.T) (projects.Store, projects.Entry) {
	t.Helper()
	store := projects.Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	entry := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Studio")
	entry.Role = "guest"
	entry.LocalFolders = make(map[string]string)
	entry.GitFolders = make(map[string]gitrepo.Binding)
	for _, name := range []string{"Assets", "Docs"} {
		id, err := projects.NewChangeID()
		if err != nil {
			t.Fatal(err)
		}
		folder := projects.Folder{ID: entry.ID + "-" + id, Name: name, Path: t.TempDir()}
		entry.Project.Folders = append(entry.Project.Folders, folder)
		entry.LocalFolders[folder.ID] = folder.Path
		entry.GitFolders[folder.ID] = gitrepo.Binding{Path: t.TempDir()}
	}
	return store, entry
}

func checkRemovedBindings(t *testing.T, store projects.Store, original projects.Entry) {
	t.Helper()
	stored, err := store.Read(original.ID)
	if err != nil {
		t.Fatal(err)
	}
	removed, kept := original.Project.Folders[0], original.Project.Folders[1]
	if _, exists := stored.Project.FolderByID(removed.ID); exists || len(stored.PendingFolderAdds) != 0 ||
		len(stored.GitFolders) != 1 || stored.GitFolders[kept.ID].Path != original.GitFolders[kept.ID].Path ||
		len(stored.LocalFolders) != 1 || stored.LocalFolders[kept.ID] != kept.Path {
		t.Fatal("removal did not clear exactly the requested folder's bindings")
	}
	for _, path := range []string{removed.Path, original.GitFolders[removed.ID].Path} {
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Fatal("removal changed a local directory", err)
		}
		if err := store.CheckFolderOwnership("", []projects.Folder{{Path: path}}); err != nil {
			t.Fatal("removed folder still reserves its path", err)
		}
	}
}

func TestUndoQueuedFolderReleasesCheckout(t *testing.T) {
	store, entry := removalFixture(t)
	id := entry.Project.Folders[0].ID
	entry.PendingFolderAdds = []string{id}
	if err := store.Save(entry); err != nil {
		t.Fatal(err)
	}
	ws := &App{store: store}
	if _, err := ws.changeFolder(entry.ID, folderEdit{removeID: id}, ""); err != nil {
		t.Fatal(err)
	}
	checkRemovedBindings(t, store, entry)
}

func TestLateRemovalWaitsForExplicitRecord(t *testing.T) {
	store, original := removalFixture(t)
	entry := original
	entry.Project.Folders = entry.Project.Folders[1:]
	if err := store.Save(entry); err != nil {
		t.Fatal(err)
	}
	session := &syncSession{role: entry.Role, manifestDir: t.TempDir()}
	ws := &App{store: store, active: &entry, engine: &syncEngine{active: session}}
	if err := ws.refreshProject(); err != nil {
		t.Fatal(err)
	}
	if len(ws.active.LocalFolders) != 2 || len(ws.active.GitFolders) != 2 {
		t.Fatal("an incomplete manifest dropped local bindings")
	}
	if err := session.publishChange("0123456789abcdef01234567", projectChange{RemoveID: original.Project.Folders[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := ws.refreshProject(); err != nil {
		t.Fatal(err)
	}
	checkRemovedBindings(t, store, original)
}

func TestFolderRemovalRollbackPreservesBindings(t *testing.T) {
	for _, failure := range []string{"local publication", "received catalog save"} {
		t.Run(failure, func(t *testing.T) {
			store, entry := removalFixture(t)
			if err := store.Save(entry); err != nil {
				t.Fatal(err)
			}
			manifestDir := filepath.Join(t.TempDir(), "manifest")
			if err := os.Mkdir(manifestDir, 0700); err != nil {
				t.Fatal(err)
			}
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /rest/config/folders", "GET /rest/config/devices":
					_, _ = w.Write([]byte("[]"))
				case "GET /rest/config/defaults/folder":
					_, _ = w.Write([]byte("{}"))
				case "PUT /rest/config/folders":
					if writes.Add(1) == 1 && failure == "local publication" {
						// Fail the subsequent atomic rename into the manifest.
						if err := os.Remove(manifestDir); err != nil {
							t.Error(err)
						}
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			session := &syncSession{
				role: entry.Role, projectID: entry.ID, project: entry.Project,
				manifestDir: manifestDir, url: server.URL, client: server.Client(),
			}
			engine := &syncEngine{root: filepath.Join(t.TempDir(), "profiles"), active: session, ignoreTemplate: testIgnoreTemplate(t)}
			ws := &App{store: store, active: &entry, engine: engine}
			removed := entry.Project.Folders[0].ID
			spaces := filepath.Join(store.Directory, "spaces.json")
			if failure == "local publication" {
				if _, err := ws.changeFolder(entry.ID, folderEdit{removeID: removed}, engine.root); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected publication failure, got %v", err)
				}
			} else {
				if err := session.publishChange("0123456789abcdef01234567", projectChange{RemoveID: removed}); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(spaces, []byte("[]"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := ws.refreshProject(); !errors.Is(err, projects.ErrSpaceMissing) {
					t.Fatalf("expected catalog save failure, got %v", err)
				}
			}
			stored, err := store.Read(entry.ID)
			if err != nil || writes.Load() != 2 || ws.active == nil || len(stored.GitFolders) != 2 ||
				len(stored.LocalFolders) != 2 || !reflect.DeepEqual(stored, *ws.active) {
				t.Fatalf("rollback lost the original bindings, writes=%d, err=%v", writes.Load(), err)
			}
			if failure == "received catalog save" {
				if err := os.Remove(spaces); err != nil {
					t.Fatal(err)
				}
				if err := ws.refreshProject(); err != nil {
					t.Fatal(err)
				}
				checkRemovedBindings(t, store, entry)
			}
		})
	}
}
