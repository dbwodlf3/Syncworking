package desktop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Use the same registered folder layout without opening a live sync engine.
func benchmarkProject(b *testing.B, count int) (*Desktop, projects.Entry, string) {
	b.Helper()
	d := &Desktop{root: b.TempDir(), library: b.TempDir(), stateDir: b.TempDir()}
	b.Cleanup(d.activityIndexes.close)
	var folders []string
	for range count {
		folders = append(folders, b.TempDir())
	}
	project, err := projects.New("Fixture", folders)
	if err != nil {
		b.Fatal(err)
	}
	entry := projects.Entry{ID: project.ID, Role: "host", Project: project}
	if err := d.registry().Save(entry); err != nil {
		b.Fatal(err)
	}
	dir := d.projectManifestDir(entry)
	if err := os.MkdirAll(dir, 0700); err != nil {
		b.Fatal(err)
	}
	return d, entry, dir
}

func BenchmarkWorkRefresh(b *testing.B) {
	d, entry, dir := benchmarkProject(b, 4)
	writer, err := manifest.WriterID(dir)
	if err != nil {
		b.Fatal(err)
	}
	// The history shares this directory with work records.
	for i := range 4000 {
		name := fmt.Sprintf("activity-text-%064x.bin", i)
		if i%10 == 0 {
			name = fmt.Sprintf("activity-device-%020d.json", i)
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)
	for i := range 400 {
		task := AgentTask{ID: fmt.Sprintf("%032x", i), ProjectID: entry.ID, FolderID: entry.Project.Folders[i%4].ID,
			Writer: writer, Device: "Test", taskStart: taskStart{Agent: "Test", Title: "Work", Scope: "file.txt"},
			taskUpdate: taskUpdate{Revision: 2, Status: "completed"}, CreatedAt: old, UpdatedAt: old.Add(time.Duration(i) * time.Second)}
		if i%20 == 0 {
			task.Status, task.UpdatedAt = "working", now
		}
		file := filepath.Join(dir, "task-"+task.ID+".json")
		data, err := json.Marshal(task)
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0600); err != nil {
			b.Fatal(err)
		}
		if err := os.Chtimes(file, old, old); err != nil {
			b.Fatal(err)
		}
	}
	r := &folderReceiver{desktop: d, state: d.stateDir, secret: "fixture"}
	if _, err := r.collect(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.Run("ProjectWork", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			work, err := d.ProjectWork(entry.ID, 30)
			if err != nil || work.Finished != 380 || len(work.Tasks) != 50 {
				b.Fatal(work.Finished, len(work.Tasks), err)
			}
		}
	})
	b.Run("Receiver", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if work, err := r.collect(b.Context()); err != nil || len(work) != 0 {
				b.Fatal(len(work), err)
			}
		}
	})
}

func BenchmarkActivityRefresh(b *testing.B) {
	d, entry, dir := benchmarkProject(b, 1)
	device := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	now := time.Now().Add(-time.Hour).UTC()
	for i := range 400 {
		batch := ProjectContributor{DeviceID: device, Name: "Fixture"}
		for j := range 25 {
			n := 25*i + j
			batch.Files = append(batch.Files, ActivityFile{FolderID: entry.Project.Folders[0].ID, Folder: "Example",
				Path: fmt.Sprintf("docs/notes-%05d.md", n), Time: now.Add(time.Duration(n) * time.Millisecond)})
		}
		if err := manifest.Write(filepath.Join(dir, activityBatchFile(device, int64(i))), batch); err != nil {
			b.Fatal(err)
		}
	}
	if err := os.Chtimes(dir, now, now); err != nil {
		b.Fatal(err)
	}
	advance := func(b *testing.B, idx *activityIndex) {
		for {
			ready, err := idx.advance(b.Context(), dir, entry.ID)
			if err != nil {
				b.Fatal(err)
			}
			if ready {
				return
			}
		}
	}
	b.Run("UnchangedInventory", func(b *testing.B) {
		idx, err := d.activityIndexes.acquire(dir)
		if err != nil {
			b.Fatal(err)
		}
		defer d.activityIndexes.release(idx)
		advance(b, idx)
		writes := func() int64 {
			var n int64
			if err := idx.db.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
				b.Fatal(err)
			}
			return n
		}
		before := writes()
		b.ReportAllocs()
		for b.Loop() {
			idx.listing = directoryListing{}
			advance(b, idx)
		}
		b.ReportMetric(float64(writes()-before)/float64(b.N), "rows-written/op")
	})
	b.Run("RecentSix", func(b *testing.B) {
		for {
			page, err := d.RecentChanges(entry.ID, 6)
			if err != nil {
				b.Fatal(err)
			}
			if !page.Indexing {
				break
			}
		}
		b.ReportAllocs()
		for b.Loop() {
			page, err := d.RecentChanges(entry.ID, 6)
			if err != nil || len(page.Changes) != 6 || page.Indexing {
				b.Fatal(err, len(page.Changes), page.Indexing)
			}
		}
	})
}
