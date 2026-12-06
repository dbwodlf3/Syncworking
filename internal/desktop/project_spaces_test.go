package desktop

import (
	"errors"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestProjectNamesAreUniqueWithinSpace(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	space, err := d.SaveProjectSpace("", "  Team  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.SaveProjectSpace("", "team"); err == nil {
		t.Fatal("duplicate space name was accepted")
	}
	if _, err := d.SaveProjectSpace(space.ID, "TEAM"); err != nil {
		t.Fatal(err)
	}
	first := makeSpaceTestEntry("a", projects.DefaultSpaceID, "Work")
	second := makeSpaceTestEntry("b", space.ID, "work")
	for _, entry := range []projects.Entry{first, second} {
		if err := d.registry().Save(entry); err != nil {
			t.Fatal(err)
		}
	}
	third := makeSpaceTestEntry("c", space.ID, " Work ")
	if _, err := d.CreateProjectInSpace(space.ID, third.Project.Name, []string{t.TempDir()}, ""); !errors.Is(err, projects.ErrNameTaken) {
		t.Fatalf("duplicate creation: %v", err)
	}
	if err := d.UpdateProject(second.ID, projects.DefaultSpaceID, "work"); !errors.Is(err, projects.ErrNameTaken) {
		t.Fatalf("duplicate move: %v", err)
	}
	if err := d.MoveProjectToSpace(second.ID, projects.DefaultSpaceID); !errors.Is(err, projects.ErrNameTaken) {
		t.Fatalf("move-only action bypassed the duplicate name: %v", err)
	}
	if err := d.UpdateProject(second.ID, projects.DefaultSpaceID, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := d.RenameProject(second.ID, "WORK"); !errors.Is(err, projects.ErrNameTaken) {
		t.Fatalf("duplicate rename: %v", err)
	}
	list, err := (&Desktop{library: d.library}).Projects()
	if err != nil || len(list.Spaces) != 2 || list.Spaces[1].Name != "TEAM" || len(list.Projects) != 2 {
		t.Fatalf("unexpected catalog after restart: %+v, %v", list, err)
	}
	entry, err := d.registry().Read(second.ID)
	if err != nil || entry.SpaceID != projects.DefaultSpaceID || entry.Label() != "Other" {
		t.Fatalf("unexpected moved project: %+v, %v", entry, err)
	}
	if err := d.MoveProjectToSpace(second.ID, space.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := d.registry().Read(second.ID)
	if err != nil || moved.SpaceID != space.ID || moved.Label() != entry.Label() || moved.PendingRename == nil || entry.PendingRename == nil || *moved.PendingRename != *entry.PendingRename {
		t.Fatalf("moving the project altered the pending rename: %+v, %v", moved, err)
	}
}

func makeSpaceTestEntry(idDigit, spaceID, name string) projects.Entry {
	id := strings.Repeat(idDigit, 32)
	return projects.Entry{ID: id, SpaceID: spaceID, Role: "host", Project: projects.Project{ID: id, Name: name}}
}
