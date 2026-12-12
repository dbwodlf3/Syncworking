package projects

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

func TestSaveRejectsUnreadableEntriesBeforeReplacingCatalogFiles(t *testing.T) {
	store := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	original := makeSpaceTestEntry("a", DefaultSpaceID, "Work")
	if err := store.Save(original); err != nil {
		t.Fatal(err)
	}
	for name, invalidate := range map[string]func(*Entry){
		"reserved filename":  func(entry *Entry) { entry.ID = "spaces" },
		"wrong project":      func(entry *Entry) { entry.Project.ID = strings.Repeat("b", 32) },
		"unknown role":       func(entry *Entry) { entry.Role = "other" },
		"broken folder":      func(entry *Entry) { entry.Project.Folders = []Folder{{ID: "invalid", Name: "Docs"}} },
		"invalid local name": func(entry *Entry) { entry.LocalName = " " },
		"outside storage":    func(entry *Entry) { entry.StorageDirectory = filepath.Join("..", "Outside") },
		"nested storage":     func(entry *Entry) { entry.StorageDirectory = filepath.Join("Default", "Work", "Docs") },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := original
			invalidate(&invalid)
			if err := store.Save(invalid); err == nil {
				t.Fatal("invalid save succeeded")
			}
			if err := store.SaveReceived(&invalid); err == nil {
				t.Fatal("invalid received save succeeded")
			}
			got, err := store.Projects()
			if err != nil || !reflect.DeepEqual(got, []Entry{original}) {
				t.Fatalf("catalog after rejected save = %+v, %v", got, err)
			}
			if _, err := os.Stat(store.spaceFile()); !os.IsNotExist(err) {
				t.Fatal("save touched the space list", err)
			}
		})
	}
}

func TestFailedReceivedSaveDoesNotCommitLocalRename(t *testing.T) {
	store := Store{Directory: t.TempDir()}
	original := makeSpaceTestEntry("a", DefaultSpaceID, "Work")
	path := t.TempDir()
	original.Project.Folders = []Folder{{ID: original.ID + "-01", Name: "Docs", Path: path}}
	if err := store.Save(original); err != nil {
		t.Fatal(err)
	}
	received := makeSpaceTestEntry("b", "", "Work")
	received.Project.Folders = []Folder{{ID: received.ID + "-01", Name: "Docs", Path: path}}
	if err := store.SaveReceived(&received); !errors.Is(err, ErrFolderOwned) {
		t.Fatalf("expected ownership error, got %v", err)
	}
	if received.LocalName != "" || received.SpaceID != "" {
		t.Fatalf("failed save applied local metadata: %+v", received)
	}
}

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
