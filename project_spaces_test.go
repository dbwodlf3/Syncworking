package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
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
	first := makeSpaceTestEntry("a", defaultSpaceID, "Work")
	second := makeSpaceTestEntry("b", space.ID, "work")
	for _, entry := range []ProjectEntry{first, second} {
		if err := d.registry().saveEntry(entry); err != nil {
			t.Fatal(err)
		}
	}
	third := makeSpaceTestEntry("c", space.ID, " Work ")
	if _, err := d.CreateProjectInSpace(space.ID, third.Project.Name, []string{t.TempDir()}, ""); !errors.Is(err, errProjectNameTaken) {
		t.Fatalf("duplicate creation: %v", err)
	}
	if err := d.UpdateProject(second.ID, defaultSpaceID, "work"); !errors.Is(err, errProjectNameTaken) {
		t.Fatalf("duplicate move: %v", err)
	}
	if err := d.UpdateProject(second.ID, defaultSpaceID, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := d.RenameProject(second.ID, "WORK"); !errors.Is(err, errProjectNameTaken) {
		t.Fatalf("duplicate rename: %v", err)
	}
	list, err := (&Desktop{library: d.library}).Projects()
	if err != nil || len(list.Spaces) != 2 || list.Spaces[1].Name != "TEAM" || len(list.Projects) != 2 {
		t.Fatalf("unexpected catalog after restart: %+v, %v", list, err)
	}
	entry, err := d.registry().readEntry(second.ID)
	if err != nil || entry.SpaceID != defaultSpaceID || entry.displayName() != "Other" {
		t.Fatalf("unexpected moved project: %+v, %v", entry, err)
	}
}

func TestProjectSpaceMigratesLegacyNamesAndResolvesImportedCollisions(t *testing.T) {
	app := &App{library: t.TempDir()}
	for _, entry := range []ProjectEntry{
		makeSpaceTestEntry("a", "", "Work"),
		makeSpaceTestEntry("b", "", "Work"),
		makeSpaceTestEntry("c", "", "Work (2)"),
	} {
		if err := writeLibraryJSON(filepath.Join(app.library, entry.ID+".json"), entry); err != nil {
			t.Fatal(err)
		}
	}
	_, entries, err := app.catalog()
	if err != nil || len(entries) != 3 {
		t.Fatalf("unexpected migrated catalog: %+v, %v", entries, err)
	}
	migrated, err := app.readStoredEntry(strings.Repeat("b", 32))
	if err != nil || migrated.SpaceID != defaultSpaceID || migrated.displayName() != "Work (3)" || migrated.Project.displayName() != "Work" {
		t.Fatalf("unexpected migrated project: %+v, %v", migrated, err)
	}
	imported := makeSpaceTestEntry("d", defaultSpaceID, "Work")
	if err := app.storeEntry(&imported, true); err != nil {
		t.Fatal(err)
	}
	if imported.displayName() != "Work (4)" || imported.Project.displayName() != "Work" {
		t.Fatalf("unexpected imported project: %+v", imported)
	}
}

func TestConcurrentProjectRegistrationRejectsDuplicateName(t *testing.T) {
	library := t.TempDir()
	results := make(chan error, 2)
	for _, digit := range []string{"a", "b"} {
		go func() {
			app := &App{library: library}
			results <- app.saveEntry(makeSpaceTestEntry(digit, defaultSpaceID, "Work"))
		}()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, errProjectNameTaken) {
		t.Fatalf("expected one registration and one duplicate: %v, %v", first, second)
	}
}

func makeSpaceTestEntry(idDigit, spaceID, name string) ProjectEntry {
	id := strings.Repeat(idDigit, 32)
	return ProjectEntry{ID: id, SpaceID: spaceID, Role: "host", Project: Project{ID: id, Name: name}}
}
