package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A restored backup lacks files that the other PCs have. They must not be deleted
// there, neither before a person has chosen it nor afterwards.
func TestReplacedFolderDeletesNothing(t *testing.T) {
	entry, pcs := testSyncedPCs(t, 2)
	manager, member, folder := pcs[0], pcs[1], entry.Project.Folders[0].ID
	manager.write(t, "plan.txt", "new plan")
	manager.write(t, "notes.txt", "notes")
	complete := func(pc syncedPC) bool {
		return pc.read("first.txt") == "first" && pc.read("plan.txt") == "new plan" && pc.read("notes.txt") == "notes"
	}
	member.write(t, "own.txt", "new work")
	await(t, "the files", func() bool { return complete(member) && manager.read("own.txt") == "new work" })
	id := member.app.active.ID
	member.app.Stop()

	backup := syncedPC{directory: filepath.Join(t.TempDir(), "backup")}
	for name, text := range map[string]string{"plan.txt": "old plan", "own.txt": "old work"} {
		backup.write(t, name, text)
		setTimes(t, filepath.Join(backup.directory, name), time.Now().AddDate(0, -1, 0))
	}
	if err := errors.Join(
		os.Mkdir(filepath.Join(backup.directory, ".stfolder"), 0700),
		os.Rename(member.directory, filepath.Join(t.TempDir(), "original")),
		os.Rename(backup.directory, member.directory),
	); err != nil {
		t.Fatal(err)
	}
	state, err := member.app.OpenProject(id, os.Getenv("SYNCWORKING_TEST_SYNCTHING"))
	if err != nil || state.Sync.Folders[0].State != "unrecognized" {
		t.Fatalf("folder shows %+v, %v", state.Sync.Folders, err)
	}
	await(t, "the connection", func() bool {
		state, err := manager.app.Status()
		return err == nil && len(state.Sync.Peers) == 1 && state.Sync.Peers[0].Connected
	})
	if !complete(manager) || member.read("plan.txt") != "old plan" {
		t.Fatal("synced a folder that nobody had chosen")
	}

	member.app.mu.Lock()
	_, err = member.app.changeFolder(id, folderEdit{moveID: folder, path: member.directory}, member.app.engine.root)
	member.app.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	await(t, "the missing files", func() bool { return complete(member) })
	for _, pc := range pcs {
		await(t, "the other version of a file", func() bool {
			copies, err := filepath.Glob(filepath.Join(pc.directory, "plan.sync-conflict-*.txt"))
			return err == nil && len(copies) == 1 && pc.read(filepath.Base(copies[0])) == "old plan"
		})
	}
	if !complete(manager) {
		t.Fatal("the restored backup deleted files on another PC")
	}
	// The page warns of this before a person chooses the folder.
	await(t, "the old version of a file that no other PC has ever changed", func() bool { return manager.read("own.txt") == "old work" })
	if copies, err := filepath.Glob(filepath.Join(manager.directory, "own.sync-conflict-*")); err != nil || len(copies) != 0 {
		t.Fatalf("conflict copies %q, %v", copies, err)
	}
}
