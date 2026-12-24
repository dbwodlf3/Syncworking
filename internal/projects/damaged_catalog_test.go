package projects

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func saveWithFolder(t *testing.T, s Store, entry Entry, path string) Entry {
	t.Helper()
	entry.Project.Folders = []Folder{{ID: entry.ID + "-01", Name: "Docs", Path: path}}
	if err := s.Save(entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

// damage leaves what a power failure can leave of a file that was not flushed.
func damage(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, make([]byte, 300), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDamagedEntryLeavesOtherProjectsUsable(t *testing.T) {
	shared := t.TempDir()
	var configured []string
	unknown := errors.New("no engine configuration")
	s := Store{Directory: t.TempDir(), FolderRoot: t.TempDir(), EngineFolders: func(entry Entry) ([]string, error) {
		if entry.Role != "host" || entry.Project.ID != strings.Repeat("a", 32) {
			t.Errorf("looked for the engine of %+v", entry)
		}
		return configured, unknown
	}}
	broken := saveWithFolder(t, s, makeSpaceTestEntry("a", DefaultSpaceID, "First"), shared)
	entry := saveWithFolder(t, s, makeSpaceTestEntry("b", DefaultSpaceID, "Second"), t.TempDir())
	file := filepath.Join(s.Directory, broken.ID+".json")
	damage(t, file)

	catalog, err := s.Catalog()
	if err != nil || !reflect.DeepEqual(catalog.Projects, []Entry{entry}) || len(catalog.Unreadable) != 1 {
		t.Fatalf("catalog = %+v, %v", catalog, err)
	}
	if got := catalog.Unreadable[0]; got.ID != broken.ID || got.File != file || got.Reason == "" {
		t.Fatalf("unreadable project = %+v", got)
	}

	// Without knowing the damaged project's folders, the others keep theirs and
	// get new storage, but do not claim another place.
	if err := s.CheckFolderOwnership(entry.ID, entry.Project.Folders); err != nil {
		t.Fatal("a registered folder was blocked", err)
	}
	entry.Project.SetDisplayName("Renamed")
	if err := s.Save(entry); err != nil {
		t.Fatal("could not rename another project", err)
	}
	created, err := s.PrepareHostProject(DefaultSpaceID, "Third", nil, []string{"Files"})
	if err != nil {
		t.Fatal("could not create a project in storage", err)
	}
	if err := s.Save(created); err != nil {
		t.Fatal(err)
	}
	added := append(slices.Clone(entry.Project.Folders), Folder{ID: entry.ID + "-02", Name: "More", Path: t.TempDir()})
	for name, err := range map[string]error{
		"added folder":  s.CheckFolderOwnership(entry.ID, added),
		"local cleanup": s.CheckFolderOwnership("", []Folder{{Path: filepath.Join(s.FolderRoot, "Default", "Leftover")}}),
	} {
		if err == nil || errors.Is(err, ErrFolderOwned) || !strings.Contains(err.Error(), file) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// With them, only a real overlap is refused.
	configured, unknown = []string{shared}, nil
	if err := s.CheckFolderOwnership(entry.ID, added); err != nil {
		t.Error("a separate folder was blocked", err)
	}
	added[1].Path = filepath.Join(shared, "inside")
	if err := s.CheckFolderOwnership(entry.ID, added); !errors.Is(err, ErrFolderOwned) {
		t.Error("the folder of a damaged project was shared again", err)
	}
	if catalog, err = s.Catalog(); err != nil || !slices.Contains(catalog.SharedPaths(), shared) {
		t.Error("a program in the folder of a damaged project counts as local", err)
	}

	// A project that is still open repairs its file with the next change.
	if err := s.Save(broken); err != nil {
		t.Fatal(err)
	}
	if catalog, err = s.Catalog(); err != nil || len(catalog.Unreadable) != 0 || len(catalog.Projects) != 3 {
		t.Fatalf("catalog after repair = %+v, %v", catalog, err)
	}
}

func TestUnresolvableFolderDoesNotBlockOtherProjects(t *testing.T) {
	s, base := Store{Directory: t.TempDir()}, t.TempDir()
	loop := filepath.Join(base, "loop")
	testlink.Directory(t, loop, filepath.Join(base, "back"))
	testlink.Directory(t, filepath.Join(base, "back"), loop)
	saveWithFolder(t, s, makeSpaceTestEntry("a", DefaultSpaceID, "First"), filepath.Join(loop, "inner"))
	second := saveWithFolder(t, s, makeSpaceTestEntry("b", DefaultSpaceID, "Second"), t.TempDir())
	if err := s.CheckFolderOwnership(second.ID, second.Project.Folders); err != nil {
		t.Fatal(err)
	}
	second.Project.Folders[0].Path = base
	if err := s.Save(second); !errors.Is(err, ErrFolderOwned) || !strings.Contains(err.Error(), "First") {
		t.Fatalf("shared a parent of another project's folder: %v", err)
	}
}

func TestSpacesSurviveADamagedList(t *testing.T) {
	s := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	team, err := s.SaveSpace("", "Team: Art")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.PrepareHostProject(team.ID, "Stored", nil, []string{"Files"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(stored); err != nil {
		t.Fatal(err)
	}
	other, err := s.SaveSpace("", "Other")
	if err != nil {
		t.Fatal(err)
	}
	linked := saveWithFolder(t, s, makeSpaceTestEntry("a", other.ID, "Linked"), t.TempDir())
	want := []Space{{DefaultSpaceID, "Default"}, {other.ID, "Space 2"}, {team.ID, "Team: Art"}}
	sortSpaces := func(spaces []Space) {
		slices.SortFunc(spaces, func(a, b Space) int { return strings.Compare(a.Name, b.Name) })
	}
	for name, lose := range map[string]func() error{
		"damaged": func() error { damage(t, s.spaceFile()); return nil },
		"missing": func() error { return os.Remove(s.spaceFile()) },
	} {
		if err := lose(); err != nil {
			t.Fatal(err)
		}
		catalog, err := s.Catalog()
		if err != nil || len(catalog.Projects) != 2 {
			t.Fatal(name, catalog, err)
		}
		for i, space := range catalog.Spaces {
			if strings.HasPrefix(space.Name, "Space ") {
				catalog.Spaces[i].Name = "Space 2" // The number depends on the order of the files.
			}
		}
		sortSpaces(catalog.Spaces)
		if !reflect.DeepEqual(catalog.Spaces, want) {
			t.Errorf("%s: spaces = %+v", name, catalog.Spaces)
		}
		linked.Project.SetDisplayName("Linked " + name)
		if err := s.Save(linked); err != nil {
			t.Errorf("%s: a project lost its space: %v", name, err)
		}
	}
	if _, err := s.SaveSpace(other.ID, "Other"); err != nil {
		t.Fatal(err)
	}
	want[1].Name = "Other"
	catalog, err := s.Catalog()
	sortSpaces(catalog.Spaces)
	if err != nil || !reflect.DeepEqual(catalog.Spaces, want) {
		t.Fatalf("spaces after a rename = %+v, %v", catalog.Spaces, err)
	}
}

func TestRemoveSpace(t *testing.T) {
	s := Store{Directory: t.TempDir()}
	team, err := s.SaveSpace("", "Team")
	if err != nil {
		t.Fatal(err)
	}
	entry := makeSpaceTestEntry("a", team.ID, "Work")
	if err := s.Save(entry); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{DefaultSpaceID, team.ID, "missing"} {
		if err := s.RemoveSpace(id); err == nil {
			t.Fatalf("removed %q", id)
		}
	}
	entry.SpaceID = DefaultSpaceID
	if err := s.Save(entry); err != nil {
		t.Fatal(err)
	}
	// A damaged project might belong to the space.
	file := filepath.Join(s.Directory, strings.Repeat("b", 32)+".json")
	damage(t, file)
	if err := s.RemoveSpace(team.ID); err == nil {
		t.Fatal("removed a space that a damaged project can use")
	}
	if err := s.Remove(strings.Repeat("b", 32)); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveSpace(team.ID); err != nil {
		t.Fatal(err)
	}
	catalog, err := s.Catalog()
	if err != nil || !reflect.DeepEqual(catalog.Spaces, []Space{{DefaultSpaceID, "Default"}}) || len(catalog.Projects) != 1 {
		t.Fatalf("catalog = %+v, %v", catalog, err)
	}
}
