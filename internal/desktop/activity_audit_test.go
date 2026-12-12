package desktop

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestActivityScanResumesAtLastCompleteRecord(t *testing.T) {
	projectID := strings.Repeat("a", 32)
	folder := projectID + "-01"
	session := &syncSession{projectID: projectID}
	cursor := activityCursor{
		Scanned:   make(map[string]bool),
		Sequences: make(map[string]int64),
		// Earlier events have no historical text to capture.
		HistoryStart: time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	change := fmt.Sprintf(`{"Type":"LocalChangeDetected","Time":"2020-01-01T00:00:00Z","Data":{"Folder":%q,"Type":"file","Path":"notes.txt","Action":"modified"}}`, folder)
	prefix := strings.Join([]string{
		strings.Repeat("x", 70<<10), // An oversized line must consume exactly its own bytes.
		change,                      // The initial inventory is not a published edit.
		fmt.Sprintf(`{"Type":"StateChanged","Data":{"Folder":%q,"From":"scanning","To":"idle"}}`, folder),
		fmt.Sprintf(`{"Type":"LocalIndexUpdated","Data":{"Folder":%q,"Sequence":42}}`, folder),
		strings.Replace(change, "notes.txt", "nested/.CoDeX/config.toml", 1),
		strings.Replace(change, "notes.txt", "project/.env.production", 1),
		strings.Replace(change, "notes.txt", "credentials.json~", 1),
		strings.Replace(change, "notes.txt", "notes.sync-conflict-20261204-101000-AAAAAAA.txt", 1),
		"",
	}, "\n")

	first := activityScan{session: session, cursor: &cursor}
	if err := first.read(strings.NewReader(prefix + change[:len(change)/2])); err != nil {
		t.Fatal(err)
	}
	if cursor.Offset != int64(len(prefix)) || !cursor.Scanned[folder] || cursor.Sequences[folder] != 42 || len(first.files) != 0 {
		t.Fatalf("unexpected first scan: cursor=%+v files=%v", cursor, first.files)
	}
	complete := prefix + change + "\n"
	next := activityScan{session: session, cursor: &cursor}
	if err := next.read(strings.NewReader(complete[cursor.Offset:])); err != nil {
		t.Fatal(err)
	}
	if cursor.Offset != int64(len(complete)) || len(next.files) != 1 || next.files[0].Path != "notes.txt" {
		t.Fatalf("unexpected resumed scan: offset=%d files=%v", cursor.Offset, next.files)
	}
}
