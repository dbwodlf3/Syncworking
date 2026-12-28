package desktop

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func textRecord(text string) string {
	return activityVersionName(activityHash([]byte(text), activityBlockSize))
}

// recordedEdit stores a text version and returns the edit that refers to it.
func (a *activityFixture) recordedEdit(folder int, path, text string) ActivityFile {
	a.t.Helper()
	hash := activityHash([]byte(text), activityBlockSize)
	if err := manifest.WriteBytes(filepath.Join(a.manifestDir, textRecord(text)), []byte(text)); err != nil {
		a.t.Fatal(err)
	}
	shared := a.entry.Project.Folders[folder]
	return ActivityFile{FolderID: shared.ID, Folder: shared.Name, Path: path, Time: a.editTime().UTC(), Comparison: "baseline", After: hash}
}

func (a *activityFixture) addBatch(profile, device string, position int64, files ...ActivityFile) string {
	a.t.Helper()
	name := activityBatchFile(device, position)
	batch := activityBatch{ProjectContributor: ProjectContributor{DeviceID: device, Name: "Studio", Files: files}}
	if err := batch.sign(profile, a.projectID, name); err != nil {
		a.t.Fatal(err)
	}
	if err := manifest.Write(filepath.Join(a.manifestDir, name), batch); err != nil {
		a.t.Fatal(err)
	}
	return name
}

func (a *activityFixture) setFolders(folders ...projects.Folder) {
	a.t.Helper()
	a.project.Folders = folders
	entry := a.entry
	entry.Project = a.project
	if err := a.d.registry().Save(entry); err != nil {
		a.t.Fatal(err)
	}
}

const testRemovalRecord = "00112233445566778899aabb" // Versions up to 1.0.13 use random IDs.

// removeFolder does what a refresh does with the removal record of a folder.
func (a *activityFixture) removeFolder(index int) projects.Folder {
	a.t.Helper()
	folder := a.project.Folders[index]
	a.setFolders(slices.Delete(slices.Clone(a.project.Folders), index, index+1)...)
	if err := a.publishChange(testRemovalRecord, projectChange{RemoveID: folder.ID}); err != nil {
		a.t.Fatal(err)
	}
	return folder
}

func (a *activityFixture) cleaned() bool { return time.Now().Before(a.cleanup.due) }

func (a *activityFixture) cleanUp() {
	a.t.Helper()
	a.cleanup = activityCleanup{}
	for range 40 {
		if a.publish(); a.cleaned() {
			return
		}
	}
	a.t.Fatal("cleaning up takes too long")
}

func (a *activityFixture) baselines() []string {
	a.t.Helper()
	files, err := os.ReadDir(a.profileFile(activityBaselines))
	if err != nil {
		a.t.Fatal(err)
	}
	var names []string
	for _, file := range files {
		names = append(names, file.Name())
	}
	return names
}

func TestRemovedFolderLeavesNoHistory(t *testing.T) {
	a := startActivity(t, 2)
	a.saved = 2 * activityCleanupPause
	profile, colleague := filepath.Dir(a.manifestDir), t.TempDir()
	other := activityTestDevice(t, colleague)
	a.save(0, "contract.txt", "first terms")
	a.save(0, "copied.txt", "text of both folders")
	a.save(1, "notes.txt", "text of both folders")
	a.publish()
	a.save(1, "notes.txt", "notes")
	a.save(0, "contract.txt", "final terms")
	a.publish()
	for name, data := range withoutTexts(a.records()) {
		if strings.Contains(data, a.project.Folders[0].ID) && strings.Contains(data, a.project.Folders[1].ID) {
			t.Fatalf("%s mixes two folders", name)
		}
	}
	// Earlier versions put the changes of all folders into one batch.
	mixed := a.addBatch(profile, a.deviceID, 1, a.recordedEdit(0, "plan.txt", "own plan"), a.recordedEdit(1, "agenda.txt", "own agenda"))
	othersMixed := a.addBatch(colleague, other, 1, a.recordedEdit(0, "offer.txt", "an offer"), a.recordedEdit(1, "report.txt", "a report"))
	others := a.addBatch(colleague, other, 2, a.recordedEdit(0, "price.txt", "a price"), a.recordedEdit(0, ".mcp.json", "a server and its key"))
	before := a.records()
	putFixture(t, filepath.Join(profile, activityBaselines, strings.Repeat("a", 64)), "copy by an earlier version")

	removed := a.removeFolder(0)
	for _, person := range indexedActivity(t, a.d, a.entry.ID, 0) {
		for _, file := range person.Files {
			if file.FolderID == removed.ID {
				t.Fatalf("the window shows a removed folder: %+v", file)
			}
		}
	}
	a.cleanUp()
	after := a.records()
	for _, text := range []string{"first terms", "final terms", "own plan", "an offer", "a price", "a server and its key"} {
		if before[textRecord(text)] == "" || after[textRecord(text)] != "" {
			t.Errorf("%q is still recorded", text)
		}
	}
	for _, text := range []string{"text of both folders", "notes", "own agenda", "a report"} {
		if after[textRecord(text)] != text {
			t.Errorf("lost %q of a shared folder", text)
		}
	}
	if data, err := os.ReadFile(filepath.Join(removed.Path, "contract.txt")); err != nil || string(data) != "final terms" {
		t.Errorf("the working file has %q, %v", data, err)
	}
	for name, data := range withoutTexts(after) {
		if name != othersMixed && strings.Contains(data, removed.ID) {
			t.Errorf("%s still mentions the removed folder", name)
		}
	}
	if _, exists := after[others]; exists || after[othersMixed] != before[othersMixed] {
		t.Error("another device's batches were not cleaned up as expected")
	}
	root, err := os.OpenRoot(a.manifestDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if batch, verified, err := loadActivityBatch(root, a.projectID, mixed); err != nil || !verified || len(batch.Files) != 1 || batch.Files[0].Path != "agenda.txt" {
		t.Errorf("rewritten batch: %+v, %v, %v", batch, verified, err)
	}
	a.checkHistory("notes.txt", "text of both folders", "notes")
	for _, name := range a.baselines() {
		if !strings.HasPrefix(name, a.project.Folders[0].ID) {
			t.Errorf("kept the private copy %s", name)
		}
	}

	// Devices that were away bring more reports. The next look finds them.
	late := a.addBatch(colleague, other, 3, a.recordedEdit(0, "late.txt", "too late"))
	a.saved = 0
	arriving := a.addBatch(colleague, other, 4, a.recordedEdit(0, "arriving.txt", "just now"))
	a.publish()
	if a.records()[late] == "" {
		t.Fatal("looked at the whole history again right away")
	}
	a.cleanUp()
	if records := a.records(); len(records) != len(after)+1 || records[arriving] == "" {
		t.Errorf("late reports: %v", slices.Collect(maps.Keys(records)))
	}
}

// No list shows an entry with a private name, but its text goes with its folder.
func TestTextsOfPrivateNamesAreDeleted(t *testing.T) {
	for name, prepare := range map[string]func(a *activityFixture, report string){
		// Versions up to 1.0.14 list .mcp.json and leave out the other name.
		"index of an earlier version": func(a *activityFixture, report string) {
			indexedActivity(a.t, a.d, a.entry.ID, 0)
			info, err := os.Stat(filepath.Join(a.manifestDir, report))
			if err != nil {
				a.t.Fatal(err)
			}
			if err := a.d.activityIndexes.use(a.manifestDir, func(idx *activityIndex) error {
				_, err := idx.db.Exec(fmt.Sprint("UPDATE events SET path='.mcp.json',latest=1 WHERE seq=0; DELETE FROM events WHERE seq=1; UPDATE batches SET size=", info.Size()))
				return err
			}); err != nil {
				a.t.Fatal(err)
			}
			a.d.activityIndexes.close()
			a.d.activityIndexes = activityIndexes{}
		},
		"report that another folder has left": func(a *activityFixture, _ string) {
			a.removeFolder(1)
			a.cleanUp()
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := startActivity(t, 3)
			a.saved = 2 * activityCleanupPause
			report := a.addBatch(filepath.Dir(a.manifestDir), a.deviceID, 1, a.recordedEdit(0, ".mcp.json", "a server and its key"),
				a.recordedEdit(0, ".npmrc", "a token"), a.recordedEdit(1, "plan.txt", "a plan"), a.recordedEdit(2, "notes.txt", "notes"))
			prepare(a, report)
			for _, person := range indexedActivity(t, a.d, a.entry.ID, 0) {
				for _, file := range person.Files {
					if file.FolderID == a.entry.Project.Folders[0].ID {
						t.Errorf("listed %+v", file)
					}
				}
			}
			before := a.records()
			a.removeFolder(0)
			a.cleanUp()
			after := a.records()
			for _, text := range []string{"a server and its key", "a token"} {
				if before[textRecord(text)] == "" || after[textRecord(text)] != "" {
					t.Errorf("%q: recorded %v before and %v after", text, before[textRecord(text)] != "", after[textRecord(text)] != "")
				}
			}
			if after[textRecord("notes")] == "" {
				t.Error("lost a text of a shared folder")
			}
		})
	}
}

func TestStopSharingDeletesTheHistoryOfTheFolder(t *testing.T) {
	takeTime(t)
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir(), t.TempDir())
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	a := &activityFixture{syncSession: ws.engine.active, t: t, d: d, entry: entry, saved: 2 * activityCleanupPause}
	profile := filepath.Dir(a.manifestDir)
	a.deviceID = activityTestDevice(t, profile)
	if err := prepareActivityAudit(a.profileFile(activityAuditFile), a.projectID); err != nil {
		t.Fatal(err)
	}
	a.addBatch(profile, a.deviceID, 1, a.recordedEdit(0, "contract.txt", "terms"))
	kept := a.addBatch(profile, a.deviceID, 2, a.recordedEdit(1, "notes.txt", "notes"))
	if _, err := d.ChangeFolder(entry.ID, "", entry.Project.Folders[0].ID); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if err := ws.refresh(); err != nil {
			t.Fatal(err)
		}
		if a.cleaned() {
			break
		}
	}
	if records := a.records(); len(records) != 2 || records[kept] == "" || records[textRecord("notes")] == "" {
		t.Fatalf("records: %v", slices.Sorted(maps.Keys(records)))
	}
}

// A report that arrives in the meantime can use a text that is still to be deleted.
func TestLongHistoryIsCleanedUpInSteps(t *testing.T) {
	a := startActivity(t, 2)
	activityCleanupTime = 0
	a.saved = 2 * activityCleanupPause
	profile := filepath.Dir(a.manifestDir)
	const reports = 3
	for report := range int64(reports) {
		var files []ActivityFile
		for i := range 4 {
			files = append(files, a.recordedEdit(0, "notes.txt", fmt.Sprint("version ", report, ".", i)))
		}
		a.addBatch(profile, a.deviceID, report+1, files...)
	}
	a.removeFolder(0)
	kept := ""
	clean := func() (left []string) {
		t.Helper()
		before := len(a.records())
		a.publish()
		records := a.records()
		// The last text and the first report can go together.
		if deleted := before - len(records); deleted > 2 {
			t.Fatalf("one refresh deleted %d files", deleted)
		}
		for name, text := range records {
			if strings.HasPrefix(name, "activity-text-") && text != kept {
				left = append(left, text)
			}
		}
		if len(left) > 0 && len(withoutTexts(records)) < reports {
			t.Fatal("deleted a report while its texts remain")
		}
		return left
	}
	left := clean()
	for len(left) > 2 {
		left = clean()
	}
	kept = left[0]
	a.addBatch(profile, a.deviceID, reports+1, a.recordedEdit(1, "copy.txt", kept))
	for !a.cleaned() {
		clean()
	}
	if records := a.records(); len(records) != 2 || records[textRecord(kept)] != kept {
		t.Fatalf("%v remain", slices.Sorted(maps.Keys(records)))
	}
}

// Nothing undoes a deletion, and sync spreads it. Without an intact record of the
// removal, or before this PC follows it, everything stays.
func TestOnlyAFollowedRemovalDeletesHistory(t *testing.T) {
	for name, change := range map[string]func(*activityFixture, string){
		"lost record": func(a *activityFixture, record string) {
			if err := os.Remove(record); err != nil {
				a.t.Fatal(err)
			}
		},
		"damaged record": func(a *activityFixture, record string) { putFixture(a.t, record, strings.Repeat("\x00", 80)) },
		"record of another project": func(a *activityFixture, record string) {
			putFixture(a.t, record, `{"RemoveID":"`+strings.Repeat("f", 32)+`-01"}`)
		},
		"record not followed yet": func(a *activityFixture, _ string) { a.project = a.entry.Project },
	} {
		t.Run(name, func(t *testing.T) {
			a := startActivity(t, 2)
			a.saved = 2 * activityCleanupPause
			a.save(0, "contract.txt", "terms")
			a.save(1, "notes.txt", "notes")
			a.publish()
			records, baselines := a.records(), a.baselines()
			a.removeFolder(0)
			change(a, a.changePath(testRemovalRecord))
			a.cleanUp()
			if !maps.Equal(a.records(), records) || !slices.Equal(a.baselines(), baselines) {
				t.Fatalf("%v and %v remain", slices.Sorted(maps.Keys(a.records())), a.baselines())
			}
		})
	}
}

func TestCleanupRechecksWhichFoldersWereRemoved(t *testing.T) {
	a := startActivity(t, 2)
	a.saved = 2 * activityCleanupPause
	activityCleanupTime = 0
	for _, text := range []string{"keep one", "keep two", "keep three"} {
		a.save(0, "notes.txt", text)
		a.publish()
	}
	a.save(1, "other.txt", "discard")
	a.publish()
	first := a.removeFolder(0)
	a.publish() // The first pass leaves two texts pending.
	if len(a.cleanup.texts) != 2 {
		t.Fatalf("expected pending cleanup, got %d", len(a.cleanup.texts))
	}
	pending := slices.Clone(a.cleanup.texts)
	// Another version of a legacy change record arrives during cleanup.
	second := a.project.Folders[0]
	a.setFolders(first)
	if err := a.publishChange(testRemovalRecord, projectChange{RemoveID: second.ID}); err != nil {
		t.Fatal(err)
	}
	a.changes = changeRecords{}
	a.publish()
	records := a.records()
	for _, name := range pending {
		if _, ok := records[name]; !ok {
			t.Error("deleted history after the folder was shared again")
		}
	}
}

// A text can move to a folder that stays. Its report may not be in the index yet when
// the removal of the old folder is known.
func TestTextOfAnotherFolderIsKept(t *testing.T) {
	const text = "terms"
	for name, arrive := range map[string]func(a *activityFixture, report func()){
		"report on its way": func(a *activityFixture, report func()) {
			a.incoming = engineFolder{State: "syncing"}
			a.publish()
			report()
			a.incoming = engineFolder{State: "idle"}
		},
		"report on a device that is away": func(a *activityFixture, report func()) {
			a.incoming = engineFolder{State: "idle", NeedTotalItems: 1}
			a.publish()
			report()
			a.incoming = engineFolder{State: "idle"}
		},
		"report during a long enumeration": func(a *activityFixture, report func()) {
			activityIndexTime = 0
			a.publish()
			report()
		},
		"report that this PC cannot publish yet": func(a *activityFixture, _ func()) {
			key := a.profileFile("key.pem")
			if err := os.Rename(key, key+".away"); err != nil {
				a.t.Fatal(err)
			}
			a.save(0, "contract.txt", text)
			if a.updateActivity(&a.d.activityIndexes); a.activityProblem == "" {
				a.t.Fatal("published a report without the key")
			}
			if err := os.Rename(key+".away", key); err != nil {
				a.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := startActivity(t, 2)
			a.saved = 2 * activityCleanupPause
			a.save(0, "contract.txt", text)
			a.publish()
			colleague, edit := t.TempDir(), a.recordedEdit(1, "contract.txt", text)
			other := activityTestDevice(t, colleague)
			removed := a.removeFolder(0)
			arrive(a, func() { a.addBatch(colleague, other, 1, edit) })
			a.cleanUp()
			records := a.records()
			if records[textRecord(text)] != text {
				t.Error("deleted a text that a shared folder uses")
			}
			reports := withoutTexts(records)
			for name, data := range reports {
				if strings.Contains(data, removed.ID) {
					t.Errorf("%s still mentions the removed folder", name)
				}
			}
			if len(reports) != 1 {
				t.Errorf("reports of the shared folder: %v", reports)
			}
		})
	}
}

func TestCleanupDoesNotWaitForeverForADeviceThatIsAway(t *testing.T) {
	a := startActivity(t, 1)
	a.saved = 2 * activityCleanupPause
	a.save(0, "contract.txt", "terms")
	a.publish()
	a.removeFolder(0)
	a.incoming.NeedTotalItems = 1
	if a.publish(); a.cleaned() || a.records()[textRecord("terms")] == "" {
		t.Fatal("did not wait for the missing records")
	}
	a.cleanup.due = time.Now().Add(-activityCleanupPause)
	if a.publish(); !a.cleaned() || len(a.records()) != 0 {
		t.Fatalf("still waits with %v", slices.Collect(maps.Keys(a.records())))
	}
}

// Sync would delete a damaged report on the devices that still have it intact.
func TestDamagedReportStays(t *testing.T) {
	a := startActivity(t, 2)
	a.saved = 2 * activityCleanupPause
	name := a.addBatch(filepath.Dir(a.manifestDir), a.deviceID, 1, a.recordedEdit(0, "plan.txt", "plan"), a.recordedEdit(1, "agenda.txt", "agenda"))
	indexedActivity(t, a.d, a.entry.ID, 0)
	// A power cut can leave zeros in a file and keep its size and time.
	file := filepath.Join(a.manifestDir, name)
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, file, strings.Repeat("\x00", int(info.Size())))
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	a.removeFolder(0)
	a.cleanUp()
	if records := a.records(); records[name] == "" || records[textRecord("agenda")] == "" || records[textRecord("plan")] != "" {
		t.Fatalf("records: %v", slices.Collect(maps.Keys(records)))
	}
}

func TestFolderAddedAgainHasItsOwnHistory(t *testing.T) {
	a := startActivity(t, 1)
	a.saved = 2 * activityCleanupPause
	for _, text := range []string{"first", "second"} {
		a.save(0, "contract.txt", text)
		a.publish()
	}
	again := a.removeFolder(0)
	again.ID = a.projectID + "-" + strings.Repeat("a", 24)
	a.setFolders(again)
	a.save(0, "contract.txt", "second") // The first scan finds the file as it was.
	a.publish()
	a.save(0, "contract.txt", "third")
	a.cleanUp()
	a.checkHistory("contract.txt", "third")
	if edit := a.history(0, "contract.txt")[0]; edit.Comparison != "text" || edit.Before != activityHash([]byte("second"), activityBlockSize) {
		t.Errorf("the first edit has no comparison: %+v", edit)
	}
	records := a.records()
	if len(records) != 3 || records[textRecord("second")] != "second" || records[textRecord("third")] != "third" {
		t.Errorf("records: %v", slices.Sorted(maps.Keys(records)))
	}
	if copies := a.baselines(); !slices.Equal(copies, []string{activityBaselineName(again.ID, "contract.txt")}) {
		t.Errorf("private copies: %v", copies)
	}
}

func TestPrivateCopiesOfEarlierVersionsStayInUse(t *testing.T) {
	a := startActivity(t, 1)
	a.save(0, "notes.txt", "one")
	a.publish()
	shared := a.project.Folders[0]
	// Version 1.0.13 left the folder out of the name. Only this copy has the text.
	earlier := func(path string) string {
		return a.profileFile(filepath.Join(activityBaselines, fmt.Sprintf("%x", sha256.Sum256([]byte(shared.ID+"\x00"+path)))))
	}
	if err := os.Rename(a.baseline(ActivityFile{FolderID: shared.ID, Path: "notes.txt"}), earlier("notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(a.manifestDir, textRecord("one"))); err != nil {
		t.Fatal(err)
	}
	putFixture(t, earlier("unknown.txt"), "of a file that nothing has looked at yet")
	waiting := projects.Folder{ID: a.projectID + "-" + strings.Repeat("a", 24), Name: "Unplugged", Path: t.TempDir()}
	a.project.Folders = append(a.project.Folders, waiting)

	a.save(0, "notes.txt", "two")
	a.cleanUp()
	if edit := a.history(0, "notes.txt")[0]; edit.Comparison != "text" || edit.Before != activityHash([]byte("one"), activityBlockSize) {
		t.Errorf("lost the comparison with the earlier text: %+v", edit)
	}
	if _, err := os.Stat(earlier("unknown.txt")); err != nil {
		t.Errorf("deleted a copy that can belong to an unplugged folder: %v", err)
	}
	a.log(scannedEvent(waiting.ID))
	a.cleanUp()
	if copies := a.baselines(); !slices.Equal(copies, []string{activityBaselineName(shared.ID, "notes.txt")}) {
		t.Errorf("private copies: %v", copies)
	}
}

func TestCleanupStaysInItsDirectory(t *testing.T) {
	directory := t.TempDir()
	outside := filepath.Join(directory, "outside.txt")
	putFixture(t, outside, "a file of the user")
	inside := filepath.Join(directory, "manifest")
	if err := os.Mkdir(inside, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(inside)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	names := []string{"missing.txt", "../outside.txt", outside}
	if left, err := removeActivityFiles(root, names, time.Now().Add(time.Minute)); !slices.Equal(left, names[1:]) || err == nil {
		t.Errorf("impossible names: %v, %v", left, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal(err)
	}
}

func TestLeavingAProjectDeletesPrivateCopies(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		d := testDesktop(t)
		entry := saveTestProject(t, d, t.TempDir())
		profile := projectProfilePath(d.root, entry.Role, entry.ID)
		if err := os.MkdirAll(filepath.Join(profile, activityBaselines), 0700); err != nil {
			t.Fatal(err)
		}
		putFixture(t, filepath.Join(profile, activityBaselines, activityBaselineName(entry.Project.Folders[0].ID, "notes.txt")), "private")
		putFixture(t, filepath.Join(profile, "key.pem"), "identity")
		if damaged {
			putFixture(t, filepath.Join(d.library, entry.ID+".json"), "\x00\x00")
		}
		if err := d.RemoveProject(entry.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(profile, activityBaselines)); !os.IsNotExist(err) {
			t.Fatalf("private copies remain, damaged registration %v: %v", damaged, err)
		}
		if _, err := os.Stat(filepath.Join(profile, "key.pem")); err != nil {
			t.Fatalf("lost the identity for a later return: %v", err)
		}
	}
}
