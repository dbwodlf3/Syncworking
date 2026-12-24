package desktop

import (
	"errors"
	"os"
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
	if _, err := d.CreateProjectWithFolders(space.ID, third.Project.Name, []string{t.TempDir()}, nil, os.Args[0]); !errors.Is(err, projects.ErrNameTaken) {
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

func TestRemoveProjectSpace(t *testing.T) {
	d := testDesktop(t)
	space, err := d.SaveProjectSpace("", "Team")
	if err != nil {
		t.Fatal(err)
	}
	ws := &App{waiting: &pendingJoin{spaceID: space.ID}, joining: Join{SpaceID: space.ID}, engine: &syncEngine{}, store: d.registry()}
	d.sessions["guest"] = ws
	if err := d.RemoveProjectSpace(space.ID); err == nil {
		t.Fatal("removed the space of a pending join")
	}
	ws.waiting = nil
	if err := d.RemoveProjectSpace(space.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := d.Projects(); err != nil || len(list.Spaces) != 1 || list.Spaces[0].ID != projects.DefaultSpaceID {
		t.Fatalf("spaces after removal: %+v, %v", list.Spaces, err)
	}
}
