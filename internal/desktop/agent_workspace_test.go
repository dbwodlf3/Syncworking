package desktop

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Old catalogs could assign one directory to two entries. Preserve this
// fixture so the reader still refuses those ambiguous registrations.
func saveLegacyOverlap(t *testing.T, d *Desktop, entry projects.Entry) {
	t.Helper()
	if err := d.registry().Save(entry); !errors.Is(err, projects.ErrFolderOwned) {
		t.Fatal("duplicate registration accepted", err)
	}
	if err := atomicfile.WriteJSON(filepath.Join(d.library, entry.ID+".json"), entry); err != nil {
		t.Fatal(err)
	}
}

func TestRegisteredWorkspaceDirectories(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Workspace")
	folder := entry.Project.Folders[0].Path
	subdir := filepath.Join(folder, "source")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "notes.txt")
	putFixture(t, file, "notes")
	for _, path := range []string{file, filepath.Join(folder, "missing"), t.TempDir()} {
		if _, problem := d.resolveTaskWorkspace(path); problem == nil || problem.status != http.StatusForbidden {
			t.Fatalf("unexpected result for %s: %+v", path, problem)
		}
	}
	if ws, problem := d.resolveTaskWorkspace(subdir); problem != nil || ws.relative != "source" {
		t.Fatalf("registered subdirectory: %+v, %+v", ws, problem)
	}

	t.Run("linked directories", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "project")
		if err := os.Symlink(folder, alias); err != nil {
			t.Skipf("cannot create directory symlink: %v", err)
		}
		// The MCP client resolves a local alias before binding to the API.
		mcpSession(t, d, filepath.Join(alias, "source"), "-claude-project")
		entry.Project.Folders[0].Path = alias
		if err := d.registry().Save(entry); err != nil {
			t.Fatal(err)
		}
		physicalSubdir, err := filepath.EvalSymlinks(subdir)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{filepath.Join(alias, "source"), physicalSubdir} {
			if ws, problem := d.resolveTaskWorkspace(path); problem != nil || ws.relative != "source" {
				t.Fatalf("registered root spelling %s: %+v, %+v", path, ws, problem)
			}
		}
		other := registerAgentProject(t, d, "Same folder")
		other.Project.Folders[0].Path = folder
		saveLegacyOverlap(t, d, other)
		if _, problem := d.resolveTaskWorkspace(filepath.Join(alias, "source")); problem == nil || problem.status != http.StatusConflict {
			t.Fatalf("two registrations for one directory: %+v", problem)
		}
	})
}
