package desktop

import (
	"maps"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/conflicts"
	"github.com/dbwodlf3/Syncworking/internal/projects"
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

// Swap the batch under the engine lock. Never wait for a transfer or hold
// the lock while reading directories. A busy session keeps its hints.
func (d *Desktop) takeConflictChanges(entry projects.Entry) conflicts.Changes {
	engine := d.projectEngine(entry.ID)
	if engine == nil || !engine.mu.TryLock() {
		return nil
	}
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || session.projectID != entry.Project.ID {
		return nil
	}
	changes := session.conflictChanges
	session.conflictChanges = nil
	return changes
}

// Check registrations and known copies on each pass. A tree walk is needed
// only for a new or stale snapshot and as a backstop for missed notifications
// or stopped engines. Flushing hints never postpones that safety scan.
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
		folders := entry.Project.Folders
		changes := d.takeConflictChanges(entry)
		if start.Before(due[entry.ID]) {
			if next, ok := last.Refresh(folders, changes, d.done); ok {
				d.storeConflicts(entry.ID, next)
				continue
			}
		}
		scan := last.Rescan(folders, d.done)
		rest := time.Duration(100*len(catalog.Projects)) * time.Since(start)
		due[entry.ID] = time.Now().Add(min(max(5*time.Minute, rest), 10*time.Minute))
		d.storeConflicts(entry.ID, scan)
	}
	maps.DeleteFunc(due, func(id string, _ time.Time) bool { return !current[id] })
	d.mu.Lock()
	defer d.mu.Unlock()
	d.conflictsSearched = true
	maps.DeleteFunc(d.fileConflicts, func(id string, _ conflicts.Snapshot) bool { return !current[id] })
}

func (d *Desktop) storeConflicts(id string, scan conflicts.Snapshot) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fileConflicts == nil {
		d.fileConflicts = make(map[string]conflicts.Snapshot)
	}
	d.fileConflicts[id] = scan
}
