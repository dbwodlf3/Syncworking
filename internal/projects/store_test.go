package projects

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

func TestProjectSpaceMigratesLegacyNamesAndResolvesImportedCollisions(t *testing.T) {
	app := Store{Directory: t.TempDir()}
	for _, entry := range []Entry{
		makeSpaceTestEntry("a", "", "Work"),
		makeSpaceTestEntry("b", "", "Work"),
		makeSpaceTestEntry("c", "", "Work (2)"),
	} {
		if err := atomicfile.WriteJSON(filepath.Join(app.Directory, entry.ID+".json"), entry); err != nil {
			t.Fatal(err)
		}
	}
	_, entries, err := app.Catalog()
	if err != nil || len(entries) != 3 {
		t.Fatalf("unexpected migrated catalog: %+v, %v", entries, err)
	}
	migrated, err := app.readStoredEntry(strings.Repeat("b", 32))
	if err != nil || migrated.SpaceID != DefaultSpaceID || migrated.Label() != "Work (3)" || migrated.Project.Label() != "Work" {
		t.Fatalf("unexpected migrated project: %+v, %v", migrated, err)
	}
	imported := makeSpaceTestEntry("d", DefaultSpaceID, "Work")
	if err := app.SaveReceived(&imported); err != nil {
		t.Fatal(err)
	}
	if imported.Label() != "Work (4)" || imported.Project.Label() != "Work" {
		t.Fatalf("unexpected imported project: %+v", imported)
	}
}

func TestConcurrentProjectRegistrationRejectsDuplicateName(t *testing.T) {
	library := t.TempDir()
	results := make(chan error, 2)
	for _, digit := range []string{"a", "b"} {
		go func() {
			app := Store{Directory: library}
			results <- app.Save(makeSpaceTestEntry(digit, DefaultSpaceID, "Work"))
		}()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrNameTaken) {
		t.Fatalf("expected one registration and one duplicate: %v, %v", first, second)
	}
}

func makeSpaceTestEntry(idDigit, spaceID, name string) Entry {
	id := strings.Repeat(idDigit, 32)
	return Entry{ID: id, SpaceID: spaceID, Role: "host", Project: Project{ID: id, Name: name}}
}
