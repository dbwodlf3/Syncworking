package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestActivityIndexMatchesVisiblePeriodAndPrivacy(t *testing.T) {
	profile := t.TempDir()
	directory := filepath.Join(profile, "manifest")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	project := strings.Repeat("a", 32)
	device := activityTestDevice(t, profile)
	now := time.Now().UTC()
	file := func(name string, daysAgo int) ActivityFile {
		return ActivityFile{FolderID: project + "-01", Folder: "Shared", Path: name, Time: now.AddDate(0, 0, -daysAgo)}
	}
	name := "activity-" + device + "-00000000000000000001.json"
	signed := activityBatch{ProjectContributor: ProjectContributor{DeviceID: device, Files: []ActivityFile{
		file("older.md", 8), file("recent.md", 4), file("private/.ssh/config", 3),
	}}}
	if err := signed.sign(profile, project, name); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Write(filepath.Join(directory, name), signed); err != nil {
		t.Fatal(err)
	}
	legacy := ProjectContributor{DeviceID: device, Files: []ActivityFile{
		file("older.md", 2), file("older.md", 1), file("recent.md", 0), file(".env", 0),
	}}
	if err := manifest.Write(filepath.Join(directory, "activity-"+device+"-00000000000000000002.json"), legacy); err != nil {
		t.Fatal(err)
	}

	idx := &activityIndex{}
	defer idx.close()
	if ready, err := idx.advance(t.Context(), directory, project); err != nil || !ready {
		t.Fatalf("building index: ready=%v err=%v", ready, err)
	}
	for _, days := range []int{7, 30} {
		since := now.AddDate(0, 0, -days)
		desktop, err := readProjectActivity(directory, project, since)
		if err != nil || len(desktop) != 1 || len(desktop[0].Files) != 2 {
			t.Fatalf("desktop report: %+v, %v", desktop, err)
		}
		for offset, expected := range desktop[0].Files {
			if expected.AuthorVerified != (expected.Path == "recent.md" || days == 30) {
				t.Fatalf("wrong trust for %d days: %+v", days, expected)
			}
			rows, total, err := idx.page(t.Context(), since, activityPage{limit: 1, offset: offset})
			if err != nil || total != 2 || len(rows) != 1 {
				t.Fatalf("index: got %d of %d, %v", len(rows), total, err)
			}
			var got agentDeviceChange
			if err := json.Unmarshal(rows[0], &got); err != nil || got.DeviceID != device || ActivityFile(got.agentFileChange) != expected {
				t.Fatalf("day range %d page %d: got %+v, %v, want %+v", days, offset, got, err, expected)
			}
		}
	}
}
