package desktop

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestActivityPeriodAndPrivacy(t *testing.T) {
	a := startActivity(t, 1)
	now := time.Now().UTC()
	file := func(name string, daysAgo int) ActivityFile {
		return ActivityFile{FolderID: a.project.Folders[0].ID, Folder: "Shared", Path: name, Time: now.AddDate(0, 0, -daysAgo)}
	}
	name := activityBatchFile(a.deviceID, 1)
	signed := activityBatch{ProjectContributor: ProjectContributor{DeviceID: a.deviceID, Name: "Studio", Files: []ActivityFile{
		file("older.md", 8), file("recent.md", 4), file("private/.ssh/config", 3),
	}}}
	if err := signed.sign(filepath.Dir(a.manifestDir), a.projectID, name); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Write(filepath.Join(a.manifestDir, name), signed); err != nil {
		t.Fatal(err)
	}
	legacy := ProjectContributor{DeviceID: a.deviceID, Name: "Impostor", Files: []ActivityFile{
		file("older.md", 2), file("older.md", 1), file("recent.md", 0), file(".env", 0),
	}}
	if err := manifest.Write(filepath.Join(a.manifestDir, activityBatchFile(a.deviceID, 2)), legacy); err != nil {
		t.Fatal(err)
	}
	verified := func(file ActivityFile) ActivityFile {
		file.AuthorVerified = true
		return file
	}
	for days, want := range map[int][]ActivityFile{
		7:  {file("older.md", 1), verified(file("recent.md", 4))},
		30: {verified(file("recent.md", 4)), verified(file("older.md", 8))},
		0:  {verified(file("recent.md", 4)), verified(file("older.md", 8))},
	} {
		// The window and agents read the same rows.
		report := indexedActivity(t, a.d, a.entry.ID, days)
		if len(report) != 1 || report[0].DeviceID != a.deviceID || report[0].Name != "Studio" || !slices.Equal(report[0].Files, want) {
			t.Fatalf("%d days: got %+v, want %+v", days, report, want)
		}
		for offset, expected := range want {
			source, err := a.d.activitySource(a.entry.ID)
			if err != nil {
				t.Fatal(err)
			}
			result, err := a.d.queryActivity(t.Context(), source, activityPage{days: days, limit: 1, offset: offset})
			if err != nil || result.total != 2 || len(result.changes) != 1 {
				t.Fatalf("index: %+v, %v", result, err)
			}
			var got agentDeviceChange
			if err := json.Unmarshal(result.changes[0], &got); err != nil || got.DeviceID != a.deviceID || ActivityFile(got.agentFileChange) != expected {
				t.Fatalf("%d days, page %d: got %+v, %v, want %+v", days, offset, got, err, expected)
			}
		}
	}
	if _, err := a.d.ProjectActivity(a.entry.ID, 1); err == nil {
		t.Fatal("accepted an unknown period")
	}
}

func TestDamagedActivityIndexIsRebuilt(t *testing.T) {
	a := startActivity(t, 1)
	a.save(0, "notes.txt", "one")
	a.publish()
	a.checkHistory("notes.txt", "one")
	filled, err := os.ReadFile(activityIndexPath(a.manifestDir))
	if err != nil {
		t.Fatal(err)
	}
	broken := slices.Clone(filled)
	copy(broken[len(broken)/4:], bytes.Repeat([]byte("damaged "), len(broken)/16))
	for name, contents := range map[string][]byte{"zeros": make([]byte, 8192), "text": []byte(strings.Repeat("not a database", 100)), "pages": broken} {
		t.Run(name, func(t *testing.T) {
			a.d.activityIndexes.close() // The app was closed while its files were damaged.
			a.d.activityIndexes = activityIndexes{}
			if err := os.WriteFile(activityIndexPath(a.manifestDir), contents, 0600); err != nil {
				t.Fatal(err)
			}
			a.checkHistory("notes.txt", "one")
		})
	}
}

func TestWindowShowsIndexingProgress(t *testing.T) {
	a := startActivity(t, 1)
	a.save(0, "notes.txt", "one")
	a.publish()
	defer func(limit time.Duration) { activityIndexTime = limit }(activityIndexTime)
	activityIndexTime = 0
	report, err := a.d.ProjectActivity(a.entry.ID, 0)
	if err != nil || !report.Indexing || report.Contributors == nil || len(report.Contributors) != 0 {
		t.Fatalf("incomplete index: %+v, %v", report, err)
	}
	a.checkHistory("notes.txt", "one")
	// Later changes keep the known history visible while they are added. The new
	// edit can be the first file that the index comes to.
	a.save(0, "notes.txt", "two")
	a.publish()
	history, err := a.d.ProjectFileHistory(a.entry.ID, a.deviceID, a.project.Folders[0].ID, "notes.txt", 0)
	if err != nil || !history.Indexing || len(history.Versions) == 0 {
		t.Fatalf("index with a new batch: %+v, %v", history, err)
	}
	a.checkHistory("notes.txt", "one", "two")

	source, err := a.d.activitySource(a.entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := a.d.activityIndexes.acquire(source.directory)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { a.d.activityIndexes.release(idx) })
	if report, err := a.d.ProjectActivity(a.entry.ID, 0); err != nil || len(report.Contributors) != 1 {
		t.Fatalf("the window did not wait for an agent's request: %+v, %v", report, err)
	}
}
