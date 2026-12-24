package desktop

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// activityFixture is an open project whose engine reports the edits that a test
// makes. It has the two ends of the engine that activity uses: its event log and
// its file index.
type activityFixture struct {
	*syncSession
	t        *testing.T
	d        *Desktop
	entry    projects.Entry
	saved    time.Duration // Age of the edits that save makes.
	latest   time.Time     // When the last one was made.
	incoming engineFolder  // What the engine says about the project's records.
	mu       sync.Mutex
	index    map[string]indexedLocalFile // By folder ID and path.
	sequence int64
}

// takeTime lets one refresh finish its work on the history. How much it gets done
// in the usual time depends on how fast the PC is at that moment.
func takeTime(t *testing.T) {
	t.Helper()
	for _, limit := range []*time.Duration{&activityPublicationTime, &activityScanTime, &activityCleanupTime, &activityIndexTime} {
		usual := *limit
		t.Cleanup(func() { *limit = usual })
		*limit = time.Minute
	}
}

func startActivity(t *testing.T, folders int) *activityFixture {
	t.Helper()
	takeTime(t)
	d := testDesktop(t)
	var paths []string
	for range folders {
		paths = append(paths, t.TempDir())
	}
	a := &activityFixture{t: t, d: d, entry: saveTestProject(t, d, paths...), incoming: engineFolder{State: "idle"}, index: map[string]indexedLocalFile{}}
	server := httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(server.Close)
	directory := d.projectManifestDir(a.entry)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	a.syncSession = &syncSession{
		url: server.URL, client: server.Client(), projectID: a.entry.Project.ID, project: a.entry.Project, role: a.entry.Role,
		manifestDir: directory, deviceID: activityTestDevice(t, filepath.Dir(directory)), done: make(chan struct{}),
	}
	// The history begins early enough for edits of some age.
	if err := manifest.Write(a.profileFile("activity-cursor.json"), activityCursor{HistoryStart: time.Now().AddDate(0, 0, -1)}); err != nil {
		t.Fatal(err)
	}
	a.restart()
	return a
}

func (a *activityFixture) serve(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	switch r.URL.Path {
	case "/rest/db/browse":
		_, _ = w.Write([]byte("[]"))
		return
	case "/rest/db/status":
		_ = json.NewEncoder(w).Encode(a.incoming)
		return
	}
	a.mu.Lock()
	local, found := a.index[query.Get("folder")+"/"+query.Get("file")]
	a.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"local": local})
}

func (a *activityFixture) profileFile(name string) string {
	return filepath.Join(filepath.Dir(a.manifestDir), name)
}

// restart does what every start of the engine does with its log.
func (a *activityFixture) restart() {
	a.t.Helper()
	if err := prepareActivityAudit(a.profileFile(activityAuditFile), a.projectID); err != nil {
		a.t.Fatal(err)
	}
	for _, folder := range a.project.Folders {
		a.log(scannedEvent(folder.ID))
	}
}

// restartEngine starts the log over before any folder was scanned.
func (a *activityFixture) restartEngine() {
	a.t.Helper()
	if err := prepareActivityAudit(a.profileFile(activityAuditFile), a.projectID); err != nil {
		a.t.Fatal(err)
	}
}

func (a *activityFixture) log(lines ...string) {
	a.t.Helper()
	f, err := os.OpenFile(a.profileFile(activityAuditFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		a.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		a.t.Fatal(err)
	}
}

// configSavedEvent is what the engine logs after a change of its folders. The
// folder with the project's records is always among them.
func (a *activityFixture) configSavedEvent(folders ...string) string {
	kept := []map[string]any{{"id": a.projectID + "-manifest", "paused": false}}
	for _, id := range folders {
		kept = append(kept, map[string]any{"id": id, "path": "somewhere"})
	}
	event, err := json.Marshal(map[string]any{"type": "ConfigSaved", "data": map[string]any{"version": 52, "folders": kept}})
	if err != nil {
		a.t.Fatal(err)
	}
	return string(event)
}

func scannedEvent(folder string) string {
	return fmt.Sprintf(`{"type":"StateChanged","data":{"folder":%q,"from":"scanning","to":"idle"}}`, folder)
}

func changeEvent(kind, folder, path, action string, at time.Time) string {
	return fmt.Sprintf(`{"type":%q,"time":%q,"data":{"folder":%q,"label":"Shared","path":%q,"type":"file","action":%q,"modifiedBy":"LOCAL"}}`,
		kind, at.Format(time.RFC3339Nano), folder, path, action)
}

// editTime is later for every edit, because the history sorts by time. The clock
// of Windows can stand still for 16 milliseconds.
func (a *activityFixture) editTime() time.Time {
	now := time.Now()
	if !now.After(a.latest) {
		now = a.latest.Add(time.Microsecond)
	}
	a.latest = now
	return now.Add(-a.saved)
}

// save edits a file and scans it as the engine does.
func (a *activityFixture) save(folder int, path, text string) {
	a.t.Helper()
	shared := a.project.Folders[folder]
	target := filepath.Join(shared.Path, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(text), 0600); err != nil {
		a.t.Fatal(err)
	}
	hash, err := hex.DecodeString(activityHash([]byte(text), activityBlockSize))
	if err != nil {
		a.t.Fatal(err)
	}
	a.mu.Lock()
	a.sequence++
	key := shared.ID + "/" + path
	a.index[key] = indexedLocalFile{Name: path, Type: "FILE_INFO_TYPE_FILE", ModifiedBy: "LOCAL", Size: int64(len(text)),
		Sequence: a.sequence, BlocksHash: hash, PreviousBlocksHash: a.index[key].BlocksHash}
	a.mu.Unlock()
	a.log(fmt.Sprintf(`{"type":"LocalIndexUpdated","data":{"folder":%q,"filenames":[%q],"sequence":%d}}`, shared.ID, path, a.sequence),
		changeEvent("LocalChangeDetected", shared.ID, path, "modified", a.editTime()), scannedEvent(shared.ID))
}

func (a *activityFixture) publish() {
	a.t.Helper()
	a.updateActivity(&a.d.activityIndexes)
	if a.activityProblem != "" {
		a.t.Fatal(a.activityProblem)
	}
}

// records returns the synced history files.
func (a *activityFixture) records() map[string]string {
	a.t.Helper()
	names, err := filepath.Glob(filepath.Join(a.manifestDir, "activity-*"))
	if err != nil {
		a.t.Fatal(err)
	}
	records := make(map[string]string)
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			a.t.Fatal(err)
		}
		records[filepath.Base(name)] = string(data)
	}
	return records
}

func (a *activityFixture) history(folder int, path string) []ActivityFile {
	a.t.Helper()
	for {
		history, err := a.d.ProjectFileHistory(a.entry.ID, a.deviceID, a.project.Folders[folder].ID, path, 0)
		if err != nil {
			a.t.Fatal(err)
		}
		if !history.Indexing {
			return history.Versions
		}
	}
}

func indexedActivity(t *testing.T, d *Desktop, id string, days int) []ProjectContributor {
	t.Helper()
	for {
		report, err := d.ProjectActivity(id, days)
		if err != nil {
			t.Fatal(err)
		}
		if !report.Indexing {
			return report.Contributors
		}
	}
}

func (a *activityFixture) checkHistory(path string, texts ...string) {
	a.t.Helper()
	versions := a.history(0, path)
	slices.Reverse(versions)
	if len(versions) != len(texts) {
		a.t.Fatalf("%s has %d recorded edits, want %d: %+v", path, len(versions), len(texts), versions)
	}
	for i, text := range texts {
		if !versions[i].AuthorVerified || versions[i].After != activityHash([]byte(text), activityBlockSize) {
			a.t.Fatalf("edit %d of %s: %+v, want %q", i+1, path, versions[i], text)
		}
	}
}

func TestActivityScanResumesAtLastCompleteRecord(t *testing.T) {
	takeTime(t)
	projectID := strings.Repeat("a", 32)
	folder := projectID + "-01"
	session := &syncSession{projectID: projectID, project: projects.Project{Folders: []projects.Folder{{ID: folder}}}}
	cursor := activityCursor{
		Scanned:   make(map[string]bool),
		Sequences: make(map[string]int64),
		// Earlier events have no historical text to capture.
		HistoryStart: time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	change := fmt.Sprintf(`{"Type":"LocalChangeDetected","Time":"2020-01-01T00:00:00Z","Data":{"Folder":%q,"Type":"file","Path":"notes.txt","Action":"modified"}}`, folder)
	names, err := json.Marshal(slices.Repeat([]string{"Assets/Characters/Hero/Animations/keyframes.json"}, 2000))
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.Join([]string{
		strings.Repeat("x", activityLineLimit+(64<<10)), // An oversized line must consume exactly its own bytes.
		change, // The initial inventory is not a published edit.
		fmt.Sprintf(`{"Type":"StateChanged","Data":{"Folder":%q,"From":"scanning","To":"idle"}}`, folder),
		// A large import names all its files in one event.
		fmt.Sprintf(`{"Type":"LocalIndexUpdated","Data":{"Folder":%q,"Filenames":%s,"Sequence":42}}`, folder, names),
		strings.Replace(change, "notes.txt", "nested/.CoDeX/config.toml", 1),
		strings.Replace(change, "notes.txt", "project/.env.production", 1),
		strings.Replace(change, "notes.txt", "credentials.json~", 1),
		strings.Replace(change, "notes.txt", "notes.sync-conflict-20261204-101000-AAAAAAA.txt", 1),
		strings.Replace(change, folder, projectID+"-02", 1), // This folder is not shared any more.
		"",
	}, "\n")

	read := func(log string) []ActivityFile {
		t.Helper()
		scan := activityScan{session: session, cursor: &cursor}
		for before := int64(-1); cursor.Offset > before; {
			before = cursor.Offset
			if err := scan.read(strings.NewReader(log[cursor.Offset:])); err != nil {
				t.Fatal(err)
			}
		}
		return scan.files
	}
	files := read(prefix + change[:len(change)/2])
	if cursor.Offset != int64(len(prefix)) || !cursor.Scanned[folder] || cursor.Sequences[folder] != 42 || len(files) != 0 {
		t.Fatalf("unexpected first scan: cursor=%+v files=%v", cursor, files)
	}
	complete := prefix + change + "\n"
	files = read(complete)
	if cursor.Offset != int64(len(complete)) || len(files) != 1 || files[0].Path != "notes.txt" {
		t.Fatalf("unexpected resumed scan: offset=%d files=%v", cursor.Offset, files)
	}
}

func TestActivityLogStartsOverOnceUsed(t *testing.T) {
	a := startActivity(t, 1)
	logSize := func() int64 {
		info, err := os.Stat(a.profileFile(activityAuditFile))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	a.save(0, "notes.txt", "one")
	a.publish()
	published := a.records()
	a.log(`{"type":"DeviceDisconnected","data":{"id":"PEER"}}`) // The engine is stopping.
	used := logSize()
	cursor, err := os.ReadFile(a.profileFile("activity-cursor.json"))
	if err != nil {
		t.Fatal(err)
	}
	a.restart()
	if size := logSize(); size >= used {
		t.Fatalf("the log grew from %d to %d bytes", used, size)
	}
	// An interruption can keep the emptied log from being noted.
	if err := os.WriteFile(a.profileFile("activity-cursor.json"), cursor, 0600); err != nil {
		t.Fatal(err)
	}
	a.restart()
	a.save(0, "notes.txt", "two")
	used = logSize()
	a.restart() // The last edit was not published before the app ended.
	if size := logSize(); size < used {
		t.Fatal("emptied a log that held an unpublished edit")
	}
	a.publish()
	a.checkHistory("notes.txt", "one", "two")
	records := a.records()
	for name, data := range published {
		if records[name] != data {
			t.Fatalf("a restarted log replaced %s", name)
		}
	}
}

// The engine starts a new index for a folder that is shared again or that has
// another directory now. The files that it finds there are no edits.
func TestFolderWithANewIndexRecordsNoEdits(t *testing.T) {
	for name, reopen := range map[string]func(*activityFixture){
		"while the project is open": func(*activityFixture) {},
		"after a restart":           (*activityFixture).restartEngine,
	} {
		t.Run(name, func(t *testing.T) {
			a := startActivity(t, 2)
			moved, other := a.project.Folders[0].ID, a.project.Folders[1].ID
			a.save(0, "notes.txt", "one")
			a.save(1, "plan.txt", "one")
			a.publish()
			a.log(a.configSavedEvent(moved, other)) // Any other change of the configuration.
			a.save(0, "notes.txt", "two")
			a.log(a.configSavedEvent(other))
			a.publish()
			published := len(withoutTexts(a.records()))
			reopen(a)
			a.log(a.configSavedEvent(moved, other))
			a.save(0, "notes.txt", "two")
			a.publish()
			if records := withoutTexts(a.records()); len(records) != published {
				t.Fatalf("the inventory counts as edits: %v", records)
			}
			a.save(0, "notes.txt", "three")
			a.save(1, "plan.txt", "two")
			a.publish()
			a.checkHistory("notes.txt", "one", "two", "three")
			if versions := a.history(1, "plan.txt"); len(versions) != 2 {
				t.Fatalf("edits of the other folder: %+v", versions)
			}
		})
	}
}

func TestActivityRecoversFromDamagedBookkeeping(t *testing.T) {
	write := func(name, contents string) func(*activityFixture) {
		return func(a *activityFixture) { putFixture(a.t, a.profileFile(name), contents) }
	}
	for name, damage := range map[string]func(*activityFixture){
		"log lost its end":     write(activityAuditFile, `{"type":"Sta`),
		"empty position":       write("activity-cursor.json", ""),
		"impossible position":  write("activity-cursor.json", `{"Offset":-1}`),
		"position beyond log":  write("activity-cursor.json", `{"Offset":1099511627776}`),
		"empty pending report": write("activity-pending.json", ""),
		"unsigned pending report of a former identity": write("activity-pending.json",
			`{"Start":0,"Next":{"Offset":1},"Batch":{"DeviceID":"`+strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")+`"}}`),
		"missing position": func(a *activityFixture) {
			if err := os.Remove(a.profileFile("activity-cursor.json")); err != nil {
				a.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := startActivity(t, 1)
			a.save(0, "notes.txt", "one")
			a.publish()
			published := a.records()
			damage(a)
			for range 2 {
				a.publish()
				if records := a.records(); !maps.Equal(records, published) {
					t.Fatalf("damage changed the history from %v to %v", published, records)
				}
			}
			a.restart()
			a.publish()
			a.save(0, "notes.txt", "two")
			a.publish()
			a.checkHistory("notes.txt", "one", "two")
			records := a.records()
			for name, data := range published {
				if records[name] != data {
					t.Fatalf("%s was replaced", name)
				}
			}
		})
	}
}

// A power cut can undo the last write of the cursor after its batch reached the disk.
func TestOlderActivityPositionRepeatsNothing(t *testing.T) {
	a := startActivity(t, 1)
	a.publish()
	cursor, err := os.ReadFile(a.profileFile("activity-cursor.json"))
	if err != nil {
		t.Fatal(err)
	}
	a.save(0, "notes.txt", "one")
	a.publish()
	published := a.records()
	if err := os.WriteFile(a.profileFile("activity-cursor.json"), cursor, 0600); err != nil {
		t.Fatal(err)
	}
	a.save(0, "other.txt", "not reported yet")
	a.publish()
	if records := a.records(); records["activity-"+a.deviceID+"-"+position(t, cursor)+".json"] == "" {
		t.Fatalf("the test did not go back to a published position: %v", records)
	} else if !maps.Equal(withoutTexts(records), withoutTexts(published)) {
		t.Fatalf("published the same edits again: %v", records)
	}
	a.save(0, "notes.txt", "two")
	a.publish()
	a.checkHistory("notes.txt", "one", "two")
}

func position(t *testing.T, data []byte) string {
	t.Helper()
	var cursor activityCursor
	if err := json.Unmarshal(data, &cursor); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%020d", cursor.position())
}

func withoutTexts(records map[string]string) map[string]string {
	batches := maps.Clone(records)
	maps.DeleteFunc(batches, func(name, _ string) bool { return strings.HasPrefix(name, "activity-text-") })
	return batches
}

func TestActivityCatchesUpWithinOneRefresh(t *testing.T) {
	a := startActivity(t, 1)
	folder := a.project.Folders[0].ID
	var events []string
	for i := range activityBatchSize + 1 {
		// Edits from before the history began need no text.
		events = append(events, changeEvent("LocalChangeDetected", folder, fmt.Sprintf("asset-%d.bin", i), "modified", time.Now().AddDate(0, 0, -2)))
	}
	a.log(events...)
	a.publish()
	if report := indexedActivity(t, a.d, a.entry.ID, 0); len(report) != 1 || len(report[0].Files) != len(events) {
		t.Fatalf("a backlog of %d changes is still waiting: %+v", len(events), report)
	}
}

func TestActivityTroubleIsNotASyncFailure(t *testing.T) {
	a := startActivity(t, 1)
	if err := os.Remove(a.profileFile(activityAuditFile)); err != nil {
		t.Fatal(err)
	}
	engine := &syncEngine{active: a.syncSession, deviceName: func() string { return "PC" }}
	if err := engine.publishDeviceMetadata(); err != nil {
		t.Fatalf("missing log became a project failure: %v", err)
	}
	if a.activityProblem == "" {
		t.Fatal("missing log was not noticed")
	}
	var name string
	if found, err := manifest.Read(filepath.Join(a.manifestDir, "device-name-"+a.deviceID+".json"), &name); err != nil || !found || name != "PC" {
		t.Fatalf("device name: %q, %v", name, err)
	}
}
