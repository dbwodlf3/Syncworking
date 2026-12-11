package desktop

import (
	"time"

	"github.com/dbwodlf3/Syncworking/internal/conflicts"
)

type FileConflict = conflicts.File

// Published snapshots are immutable. A newly registered project waits for its own scan.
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
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-d.done:
			return
		case <-timer.C:
			d.scanFileConflicts()
			timer.Reset(4 * time.Second)
		}
	}
}

func (d *Desktop) scanFileConflicts() {
	entries, err := d.registry().Projects()
	if err != nil {
		return
	}
	snapshot := make(map[string]conflicts.Snapshot)
	for _, entry := range entries {
		if err := d.registry().FolderOwnership(entries, entry); err != nil {
			continue
		}
		snapshot[entry.ID] = conflicts.Scan(entry.Project.Folders, d.done)
	}
	d.mu.Lock()
	d.fileConflicts = snapshot
	d.mu.Unlock()
}
