package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestDamagedProjectLeavesOthersUsable(t *testing.T) {
	d := testDesktop(t)
	shared := t.TempDir()
	broken := saveTestProject(t, d, shared)
	profile := filepath.Dir(d.projectManifestDir(broken))
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`<configuration><folder id="%s-01" path="%s"/></configuration>`, broken.ID, escapeXML(shared))
	putFixture(t, filepath.Join(profile, "config.xml"), config)
	file := filepath.Join(d.library, broken.ID+".json")
	putFixture(t, file, "\x00\x00\x00\x00")

	project, err := projects.New("Other", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	other := projects.Entry{ID: project.ID, Project: project, Role: "host"}
	if err := d.registry().Save(other); err != nil {
		t.Fatal("a damaged project blocked another one", err)
	}
	if _, err := d.ChangeFolder(other.ID, filepath.Join(shared, "inner"), ""); !errors.Is(err, projects.ErrFolderOwned) {
		t.Fatal("shared the folder of a damaged project", err)
	}
	if _, err := d.ChangeFolder(other.ID, t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	d.failures[broken.ID] = sessionFailure{message: "could not start"}
	list, err := d.Projects()
	if err != nil || len(list.Projects) != 1 || len(list.Unreadable) != 1 || list.Unreadable[0].File != file || len(list.Joins) != 0 {
		t.Fatalf("project list = %+v, %v", list, err)
	}
	if _, problem := d.resolveTaskWorkspace(shared); problem == nil || problem.code != "project_library_unavailable" {
		t.Fatalf("workspace of a damaged project: %+v", problem)
	}

	if err := d.RemoveProject(broken.ID); err != nil {
		t.Fatal(err)
	}
	if list, err = d.Projects(); err != nil || len(list.Projects) != 1 || len(list.Unreadable) != 0 || len(list.Joins) != 0 || len(list.States) != 0 {
		t.Fatalf("project list after removal = %+v, %v", list, err)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatal("removal touched the shared folder", err)
	}
}
