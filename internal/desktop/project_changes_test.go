package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func folderNames(project projects.Project) string {
	var names []string
	for _, folder := range project.Folders {
		names = append(names, folder.Name)
	}
	return strings.Join(names, ",")
}

func TestDamagedChangeRecordsAreRepaired(t *testing.T) {
	project, err := projects.New("Studio", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	project.Folders[0].Name = "Shared"
	baseline := project.ForSharing()
	added, removed := strings.Repeat("a", 24), strings.Repeat("b", 24)
	assets := projects.Folder{ID: project.ID + "-" + added, Name: "Assets"}
	docs := projects.Folder{ID: project.ID + "-" + removed, Name: "Docs"}
	for name, contents := range map[string]string{
		"empty": "", "zeros": strings.Repeat("\x00", 200), "other type": `{"Folder":"Assets"}`, "oversized": `{"Name":"` + strings.Repeat("a", manifest.MaxRecordBytes) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			session := &syncSession{role: "guest", manifestDir: t.TempDir()}
			if err := manifest.Write(filepath.Join(session.manifestDir, "baseline.json"), baseline); err != nil {
				t.Fatal(err)
			}
			for id, change := range map[string]projectChange{
				added:                   {Folder: &assets},
				removed:                 {Folder: &docs},
				removalID(docs.ID):      {RemoveID: docs.ID},
				strings.Repeat("c", 24): {Name: "Renamed", Revision: 1},
			} {
				if err := session.publishChange(id, change); err != nil {
					t.Fatal(err)
				}
			}
			records := []string{session.changePath(added), session.changePath(removalID(docs.ID))}
			var intact []string
			for _, path := range records {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				intact = append(intact, string(data))
				putFixture(t, path, contents)
			}
			merge := func(current projects.Project, want string) {
				t.Helper()
				merged, err := session.mergeProject(current)
				if err != nil || folderNames(merged.project) != want || merged.project.Label() != "Renamed" || !merged.removed[docs.ID] {
					t.Fatalf("merged %+v, %v; want folders %s", merged, err, want)
				}
			}
			merge(project, "Shared") // This PC never knew the added folder.
			if data, err := os.ReadFile(records[0]); err != nil || string(data) != contents {
				t.Fatalf("replaced a record without knowing its contents: %q, %v", data, err)
			}
			knowing := project
			knowing.Folders = append(knowing.Folders[:1:1], assets)
			merge(knowing, "Shared,Assets")
			for i, path := range records {
				if data, err := os.ReadFile(path); err != nil || string(data) != intact[i] {
					t.Fatalf("record is still damaged: %q, %v", data, err)
				}
			}
			merge(project, "Shared,Assets") // Now every PC learns about it.
		})
	}
}

// The records of a project can arrive after its folders, and an engine that has
// started again can hand them out late.
func TestFolderStaysUntilItsRemovalArrives(t *testing.T) {
	project, err := projects.New("Studio", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	session := &syncSession{role: "guest", manifestDir: t.TempDir()}
	if err := manifest.Write(filepath.Join(session.manifestDir, "baseline.json"), project.ForSharing()); err != nil {
		t.Fatal(err)
	}
	record := strings.Repeat("a", 24)
	added := projects.Folder{ID: project.ID + "-" + record, Name: "Assets"}
	project.Folders = append(project.Folders, added)
	check := func(folders int, removed bool) {
		t.Helper()
		session.changes = changeRecords{}
		merged, err := session.mergeProject(project)
		if err != nil || len(merged.project.Folders) != folders || merged.removed[added.ID] != removed {
			t.Fatalf("merged %+v, %v; want %d folders", merged, err, folders)
		}
	}
	check(2, false)
	if err := session.publishChange(record, projectChange{Folder: &added}); err != nil {
		t.Fatal(err)
	}
	check(2, false)
	if err := session.publishChange(removalID(added.ID), projectChange{RemoveID: added.ID}); err != nil {
		t.Fatal(err)
	}
	check(1, true)
}

func TestDamagedProjectBaselineIsReplaced(t *testing.T) {
	project, err := projects.New("Studio", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	session := &syncSession{role: "host", manifestDir: t.TempDir()}
	baseline := filepath.Join(session.manifestDir, "baseline.json")
	for _, contents := range []string{"", "null"} {
		putFixture(t, baseline, contents)
		for _, session.role = range []string{"guest", "host"} {
			if merged, err := session.mergeProject(project); err != nil || len(merged.project.Folders) != 1 {
				t.Fatalf("%s cannot use the project with baseline %q: %+v, %v", session.role, contents, merged, err)
			}
		}
	}
	if err := session.writeProjectManifest(project); err != nil {
		t.Fatal(err)
	}
	var saved projects.Project
	if found, err := manifest.Read(baseline, &saved); err != nil || !found || saved.ID != project.ID || saved.Folders[0].Path != "" {
		t.Fatalf("baseline: %+v, %v", saved, err)
	}
	before, err := os.ReadFile(baseline)
	if err != nil {
		t.Fatal(err)
	}
	project.Folders = nil
	if err := session.writeProjectManifest(project); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(baseline); err != nil || string(after) != string(before) {
		t.Fatalf("replaced an intact baseline: %q, %v", after, err)
	}
}

func TestFoldersAddedOfflineCanExceedTheLimitTogether(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	var paths []string
	for range projects.MaxFolders - 1 {
		paths = append(paths, t.TempDir())
	}
	entry := saveTestProject(t, d, paths...)
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		id := strings.Repeat(fmt.Sprint(i), 24)
		folder := projects.Folder{ID: entry.Project.ID + "-" + id, Name: "Added " + fmt.Sprint(i)}
		if err := ws.engine.publishChange(id, projectChange{Folder: &folder}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ws.refreshProject(); err != nil {
		t.Fatal(err)
	}
	saved, err := d.registry().Read(entry.ID)
	if err != nil || len(saved.Project.Folders) != projects.MaxFolders+1 {
		t.Fatalf("lost a folder: %+v, %v", saved.Project.Folders, err)
	}
	if _, err := d.ChangeFolder(entry.ID, t.TempDir(), ""); !errors.Is(err, projects.ErrTooManyFolders) {
		t.Fatalf("one more folder: %v", err)
	}
	// Version 1.0.13 refuses a project file with more folders than the limit.
	var announced projects.Project
	if _, err := manifest.Read(filepath.Join(ws.engine.active.manifestDir, "project.json"), &announced); err != nil || len(announced.Folders) != projects.MaxFolders {
		t.Fatalf("announced %d folders, %v", len(announced.Folders), err)
	}
}

// One PC must not fill the disks of the others with folders.
func TestRecordsOfOtherPCsAddALimitedNumberOfFolders(t *testing.T) {
	project := projects.Project{ID: strings.Repeat("a", 32), Name: "Studio"}
	session := &syncSession{manifestDir: t.TempDir(), role: "guest"}
	add := func(first, count int) (folders []projects.Folder) {
		t.Helper()
		for i := range count {
			id := fmt.Sprintf("%024x", first+i)
			folder := projects.Folder{ID: project.ID + "-" + id, Name: "Folder " + id}
			if err := session.publishChange(id, projectChange{Folder: &folder}); err != nil {
				t.Fatal(err)
			}
			folders = append(folders, folder)
		}
		return folders
	}
	add(0, maxMergedFolders+20)
	merged, err := session.mergeProject(project)
	if err != nil || len(merged.project.Folders) != maxMergedFolders {
		t.Fatalf("took over %d folders, %v", len(merged.project.Folders), err)
	}
	project.Folders = add(1000, maxMergedFolders+5) // These are here already.
	session.changes = changeRecords{}
	if merged, err = session.mergeProject(project); err != nil || !slices.Equal(merged.project.Folders, project.Folders) {
		t.Fatalf("has %d folders, %v", len(merged.project.Folders), err)
	}
}

func TestChangeRecordsAreReadAgainOnlyAfterAChange(t *testing.T) {
	project, err := projects.New("Studio", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	session := &syncSession{role: "guest", manifestDir: t.TempDir()}
	merge := func(folders int) time.Time {
		t.Helper()
		merged, err := session.mergeProject(project)
		if err != nil || len(merged.project.Folders) != folders {
			t.Fatalf("merged %+v, %v", merged, err)
		}
		return session.changes.read
	}
	quiet := time.Now().Add(-time.Minute)
	if err := os.Chtimes(session.manifestDir, quiet, quiet); err != nil {
		t.Fatal(err)
	}
	first := merge(1)
	if merge(1) != first {
		t.Fatal("read an unchanged directory again")
	}
	folder := projects.Folder{ID: project.ID + "-" + strings.Repeat("a", 24), Name: "Assets"}
	if err := session.publishChange(strings.Repeat("a", 24), projectChange{Folder: &folder}); err != nil {
		t.Fatal(err)
	}
	merge(2)
	// The coarse time of a directory proves nothing right after a change. The next
	// merge has to read the records again.
	session.changes.records, session.changes.read = nil, session.changes.modified.Add(time.Second)
	merge(2)
}

func TestFolderEditsReachOtherDevicesLater(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	unplugged := filepath.Join(t.TempDir(), "unplugged")
	entry := saveTestProject(t, d, t.TempDir(), unplugged)
	original, missing := entry.Project, entry.Project.Folders[1].ID

	// Sync is stopped, and one folder is missing on this PC.
	if _, err := d.ChangeFolder(entry.ID, "", missing); err != nil {
		t.Fatal(err)
	}
	state, err := d.ChangeFolder(entry.ID, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	added := state.Entry.Project.Folders[1]
	saved, err := d.registry().Read(entry.ID)
	if err != nil || len(saved.Project.Folders) != 2 || saved.PendingFolderAdds[0] != added.ID || saved.PendingFolderRemoves[0] != missing {
		t.Fatalf("edits were not kept: %+v, %v", saved, err)
	}

	ws := openFakeSession(t, d, fake, saved)
	if err := ws.engine.configure(saved.Project); err != nil {
		t.Fatal(err)
	}
	// Nothing can be stored in place of this directory.
	obstacle := ws.engine.active.changePath(removalID(missing))
	if err := os.Mkdir(obstacle, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ws.refreshProject(); err == nil {
		t.Fatal("ignored a failed publication")
	}
	if len(ws.active.Project.Folders) != 2 || len(ws.active.PendingFolderRemoves) != 1 {
		t.Fatalf("a failed publication undid the edits: %+v", ws.active)
	}
	if err := os.Remove(obstacle); err != nil {
		t.Fatal(err)
	}
	if err := ws.refreshProject(); err != nil {
		t.Fatal(err)
	}
	saved, err = d.registry().Read(entry.ID)
	if err != nil || len(saved.Project.Folders) != 2 || len(saved.PendingFolderAdds)+len(saved.PendingFolderRemoves) != 0 {
		t.Fatalf("edits are still pending: %+v, %v", saved, err)
	}
	peer := syncSession{role: "guest", manifestDir: ws.engine.active.manifestDir}
	merged, err := peer.mergeProject(original)
	if err != nil || !merged.removed[missing] || len(merged.project.Folders) != 2 || merged.project.Folders[1].ID != added.ID {
		t.Fatalf("another PC has %+v, %v", merged, err)
	}

	// While sync runs, an edit lasts even if it cannot be published at once.
	obstacle = ws.engine.active.changePath(removalID(added.ID))
	if err := os.Mkdir(obstacle, 0700); err != nil {
		t.Fatal(err)
	}
	state, err = d.ChangeFolder(entry.ID, "", added.ID)
	if err != nil || len(state.Entry.Project.Folders) != 1 || len(state.Entry.PendingFolderRemoves) != 1 || fake.folders[added.ID] != nil {
		t.Fatalf("removal with a full disk: %+v, %v", state, err)
	}
	if err := os.Remove(obstacle); err != nil {
		t.Fatal(err)
	}
	if err := ws.refreshProject(); err != nil || len(ws.active.Project.Folders) != 1 || len(ws.active.PendingFolderRemoves) != 0 {
		t.Fatalf("removal was not published: %+v, %v", ws.active, err)
	}
}
