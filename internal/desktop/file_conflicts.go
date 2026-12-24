package desktop

import (
	"maps"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/conflicts"
)

type FileConflict = conflicts.File

// A published snapshot is immutable. A newly registered project waits for its own scan.
func (d *Desktop) conflictSnapshot(id string) (conflicts.Snapshot, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	scan, ok := d.fileConflicts[id]
	return scan, ok
}

func (d *Desktop) projectConflicts(id string) (conflicts.List, bool) {
	scan, ok := d.conflictSnapshot(id)
	return scan.Files, ok
}

func (d *Desktop) monitorFileConflicts() {
	due := make(map[string]time.Time)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-d.done:
			return
		case <-timer.C:
			d.scanDueConflicts(due)
			timer.Reset(4 * time.Second)
		}
	}
}

// scanDueConflicts lets a project rest in proportion to its last scan, because
// a scan looks at every directory. All scans together take about a hundredth of
// the time, or more when five minutes, the longest rest, are too short for that.
// A result that no longer fits the project is replaced at once.
func (d *Desktop) scanDueConflicts(due map[string]time.Time) {
	store := d.registry().ResolvingOnce()
	catalog, err := store.Catalog()
	if err != nil {
		return
	}
	current := make(map[string]bool)
	for _, entry := range catalog.Projects {
		if err := store.FolderOwnership(catalog, entry); err != nil {
			continue
		}
		current[entry.ID] = true
		start := time.Now()
		last, _ := d.conflictSnapshot(entry.ID)
		if start.Before(due[entry.ID]) && last.Fits(entry.Project.Folders) {
			continue
		}
		scan, complete := last.Rescan(entry.Project.Folders, d.done)
		rest := time.Duration(100*len(catalog.Projects)) * time.Since(start)
		if complete {
			rest /= 10 // The next scan reads only what has changed, which takes much less time.
		}
		// The PC can have been asleep during the scan.
		due[entry.ID] = time.Now().Add(min(rest, 5*time.Minute))
		d.mu.Lock()
		if d.fileConflicts == nil {
			d.fileConflicts = make(map[string]conflicts.Snapshot)
		}
		d.fileConflicts[entry.ID] = scan
		d.mu.Unlock()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.conflictsSearched = true
	maps.DeleteFunc(d.fileConflicts, func(id string, _ conflicts.Snapshot) bool { return !current[id] })
}
