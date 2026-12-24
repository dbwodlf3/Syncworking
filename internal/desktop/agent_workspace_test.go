package desktop

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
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
		testlink.Directory(t, alias, folder)
		// The MCP client resolves a local alias before binding to the API.
		mcpSession(t, d, filepath.Join(alias, "source"), "-claude-project")
		entry.Project.Folders[0].Path = alias
		if err := d.registry().Save(entry); err != nil {
			t.Fatal(err)
		}
		physicalSubdir, err := realpath.Resolve(subdir)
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

// Work for other PCs outlasts a drive that is away, but not the registration.
func TestWorkFollowsTheRegistrationOfItsFolder(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry, other := registerAgentProject(t, d, "Render"), registerAgentProject(t, d, "Other")
	physical, drive := entry.Project.Folders[0].Path, filepath.Join(t.TempDir(), "drive")
	register := func(path string) {
		t.Helper()
		entry.Project.Folders[0].Path = path
		if err := atomicfile.WriteJSON(filepath.Join(d.library, entry.ID+".json"), entry); err != nil {
			t.Fatal(err)
		}
	}
	connect := func(target string) {
		t.Helper()
		if err := os.Remove(drive); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if target != "" {
			testlink.Directory(t, drive, target)
		}
	}
	damage := func(entry projects.Entry) { putFixture(t, filepath.Join(d.library, entry.ID+".json"), "{") }
	connect(physical)
	register(drive)
	ws, problem := d.resolveTaskWorkspace(drive)
	if problem != nil {
		t.Fatal(problem)
	}
	unknown := errors.New("unknown")
	for _, step := range []struct {
		name   string
		change func()
		want   error
	}{
		{"in place", func() {}, nil},
		{"the drive is away", func() { connect("") }, nil},
		{"another project cannot be read either", func() { damage(other) }, nil},
		{"the drive is back", func() { connect(physical) }, nil},
		{"the project cannot be read", func() { damage(entry) }, unknown},
		{"another drive has its letter", func() { register(drive); connect(t.TempDir()) }, handoff.ErrUnbound},
		{"a place that does not exist yet", func() { connect(physical); register(filepath.Join(drive, "planned")) }, handoff.ErrUnbound},
		{"the project is gone", func() { os.Remove(filepath.Join(d.library, entry.ID+".json")) }, handoff.ErrUnbound},
	} {
		step.change()
		got := d.stillShared(ws)
		if got != nil && !errors.Is(got, handoff.ErrUnbound) {
			got = unknown
		}
		if got != step.want {
			t.Errorf("%s: %v, want %v", step.name, got, step.want)
		}
	}
}
