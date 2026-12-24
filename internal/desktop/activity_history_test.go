package desktop

import (
	"bytes"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func verifyActivityHistorySync(t *testing.T, host *App, guest *Desktop, state DesktopState, guestID string) {
	t.Helper()
	folder := state.Entry.Project.Folders[0]
	const name = "baseline.txt"
	prior := "already here"
	for revision, text := range []string{"first recorded edit", "second recorded edit"} {
		// In one step, because the engine records what it finds in between.
		if err := atomicfile.Replace(filepath.Join(folder.Path, name), t.TempDir(), []byte(text)); err != nil {
			t.Fatal(err)
		}
		if err := host.engine.active.api(http.MethodPost, "db/scan?folder="+folder.ID, nil, nil); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(35 * time.Second)
		for {
			if err := host.engine.publishDeviceMetadata(); err != nil {
				t.Fatal(err)
			}
			history, err := guest.ProjectFileHistory(guestID, state.Sync.DeviceID, folder.ID, name, 7)
			if err != nil {
				t.Fatal(err)
			}
			if len(history.Versions) == revision+1 {
				edit := history.Versions[0]
				if !edit.AuthorVerified || edit.Comparison != "text" || edit.Before != activityHash([]byte(prior), activityBlockSize) || edit.After != activityHash([]byte(text), activityBlockSize) {
					t.Fatalf("wrong versions for edit %d: %+v", revision+1, edit)
				}
				comparison, err := guest.CompareActivityVersions(guestID, edit.Before, edit.After)
				if err != nil {
					t.Fatal(err)
				}
				if comparison.Mode == "diff" && len(comparison.Hunks) == 1 && len(comparison.Hunks[0]) == 2 &&
					comparison.Hunks[0][0].Kind == "original" && comparison.Hunks[0][0].Text == prior &&
					comparison.Hunks[0][1].Kind == "copy" && comparison.Hunks[0][1].Text == text {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("edit %d did not reach the second device: %+v", revision+1, history)
			}
			time.Sleep(150 * time.Millisecond)
		}
		prior = text
	}
}

func TestActivityVersionReadsVerifiedBoundedText(t *testing.T) {
	root := t.TempDir()
	text := []byte("한 줄의 기록\n")
	digest := activityHash(text, activityBlockSize)
	target := filepath.Join(root, activityVersionName(digest))
	if err := os.WriteFile(target, text, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := activityVersion(root, digest); err != nil || !bytes.Equal(text, got) {
		t.Fatalf("saved version: %q, %v", got, err)
	}
	for _, data := range [][]byte{[]byte("different"), bytes.Repeat([]byte("x"), diff.MaxTextBytes+1)} {
		if err := os.WriteFile(target, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := activityVersion(root, digest); err == nil {
			t.Fatal("accepted invalid version contents")
		}
	}
	if _, err := activityVersion(root, strings.Repeat("!", 64)); err == nil {
		t.Fatal("accepted an invalid version ID")
	}
	if !validVersionHash(digest) || validVersionHash(strings.ToUpper(digest)) {
		t.Fatal("one version can have several IDs")
	}
	for _, size := range []int{0, diff.MaxTextBytes} {
		data := bytes.Repeat([]byte("x"), size)
		if err := os.WriteFile(target, data, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := activityBytes(root, filepath.Base(target)); err != nil || !bytes.Equal(data, got) {
			t.Fatalf("reading %d bytes: got %d, %v", size, len(got), err)
		}
	}
	multi := bytes.Repeat([]byte("source\n"), 70000)
	for _, block := range []int{activityBlockSize, 2 * activityBlockSize, 4 * activityBlockSize} {
		if !matchesActivityHash(multi, activityHash(multi, block)) {
			t.Fatal("did not recognize a multi-block version")
		}
	}
}

func TestActivityCaptureBindsHistoryToIndexedVersions(t *testing.T) {
	source := t.TempDir()
	project, err := projects.New("History", []string{source})
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "manifest")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	const name = "notes.txt"
	data := []byte("first")
	var previous []byte
	sequence := int64(1)
	ignored := false
	var index atomic.Value
	updateIndex := func() {
		current, _ := hex.DecodeString(activityHash(data, activityBlockSize))
		index.Store(map[string]any{"local": map[string]any{
			"name": name, "type": "FILE_INFO_TYPE_FILE", "size": len(data), "ignored": ignored, "modifiedBy": "DESKTOP",
			"sequence": sequence, "blocksHash": current, "previousBlocksHash": previous,
		}})
	}
	updateIndex()
	var browseAttempts atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("folder") != project.Folders[0].ID {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/rest/db/browse" {
			if r.URL.Query().Get("prefix") != "" {
				t.Error("seed visited a private directory")
				http.NotFound(w, r)
				return
			}
			if browseAttempts.Add(1) == 1 {
				http.Error(w, "index starting", http.StatusServiceUnavailable)
				return
			}
			json.NewEncoder(w).Encode([]map[string]any{
				{"name": ".Git", "type": "FILE_INFO_TYPE_DIRECTORY"},
				{"name": "local.pem", "type": "FILE_INFO_TYPE_FILE", "size": 5},
				{"name": name, "type": "FILE_INFO_TYPE_FILE", "size": len("first")},
			})
			return
		}
		if r.URL.Path != "/rest/db/file" || r.URL.Query().Get("file") != name {
			t.Errorf("unexpected index lookup: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(index.Load())
	}))
	defer api.Close()
	s := &syncSession{project: project, projectID: project.ID, url: api.URL, client: api.Client(), manifestDir: directory}
	file := ActivityFile{FolderID: project.Folders[0].ID, Path: name, Time: time.Now()}
	save := func(contents []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(source, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(data)
	// Upgrading a previously indexed folder can seed its first comparison even
	// if Syncthing has no initial inventory events to replay.
	for i := 0; i < 3; i++ {
		s.seedActivityBaselines(map[string]bool{file.FolderID: true})
	}
	if base, err := os.ReadFile(s.baseline(file)); err != nil || !bytes.Equal(base, data) {
		t.Fatalf("private baseline = %q, %v", base, err)
	}
	if files, err := os.ReadDir(directory); err != nil || len(files) != 0 {
		t.Fatal("seeding published unedited files")
	}
	previous, _ = hex.DecodeString(activityHash(data, activityBlockSize))
	data = []byte("second")
	sequence++
	save(data)
	capture := func(at int64, want string) ActivityFile {
		t.Helper()
		updateIndex()
		entry := file
		if err := s.captureActivity(&entry, "DESKTOP", at, true); err != nil || entry.Comparison != want {
			t.Fatalf("capture = %+v, %v; want %s", entry, err, want)
		}
		return entry
	}
	capture(1, "unavailable")
	ignored = true
	capture(2, "unavailable")
	ignored = false
	edit := capture(2, "text")
	if retry := capture(2, "text"); retry.Before != edit.Before || retry.After != edit.After {
		t.Fatal("retry changed the recorded pair")
	}
	save([]byte("newest"))
	capture(2, "unavailable")
	data = []byte{0, 1, 2}
	save(data)
	capture(2, "binary")
	data = make([]byte, diff.MaxTextBytes+1)
	capture(2, "large")
	data = []byte("first recorded version")
	previous = nil
	save(data)
	first := capture(2, "baseline")
	preview, err := recordedActivityText(directory, first.After)
	if err != nil || preview.Mode != "text" || preview.Text != string(data) {
		t.Fatalf("first observation lost its text: %+v, %v", preview, err)
	}
}

func TestProjectActivityOrdersFilesByLatestDetection(t *testing.T) {
	d := testDesktop(t)
	entry := saveTestProject(t, d, t.TempDir())
	device := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	if report := indexedActivity(t, d, entry.ID, 0); len(report) != 0 {
		t.Fatalf("project that was never opened has activity: %+v", report)
	}
	directory := d.projectManifestDir(entry)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	file := func(path string, at time.Time) ActivityFile {
		return ActivityFile{FolderID: entry.Project.Folders[0].ID, Folder: "Shared", Path: path, Time: at}
	}
	batch := ProjectContributor{DeviceID: device, Files: []ActivityFile{
		file("a.txt", now), file("z.txt", now), file("b.txt", now), file("z.txt", now.Add(time.Second)),
	}}
	if err := manifest.Write(filepath.Join(directory, "activity-"+device+"-00000000000000000001.json"), batch); err != nil {
		t.Fatal(err)
	}
	report := indexedActivity(t, d, entry.ID, 0)
	if len(report) != 1 || len(report[0].Files) != 3 {
		t.Fatalf("report: %+v", report)
	}
	for i, want := range []string{"z.txt", "a.txt", "b.txt"} {
		if report[0].Files[i].Path != want {
			t.Fatalf("position %d: got %q, want %q", i, report[0].Files[i].Path, want)
		}
	}
}

func TestRecentChangesOfAllDevicesComeNewestFirst(t *testing.T) {
	takeTime(t)
	d := testDesktop(t)
	entry := saveTestProject(t, d, t.TempDir())
	directory := d.projectManifestDir(entry)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for name, minutes := range map[string][]int{"Studio": {5, 50, 8 * 24 * 60}, "Office": {20, 90}} {
		device := strings.TrimSuffix(strings.Repeat(strings.Repeat(name[:1], 7)+"-", 8), "-")
		batch := ProjectContributor{DeviceID: device, Name: name}
		for _, ago := range minutes {
			batch.Files = append(batch.Files, ActivityFile{FolderID: entry.Project.Folders[0].ID, Folder: "Shared",
				Path: strconv.Itoa(ago) + ".txt", Time: now.Add(-time.Duration(ago) * time.Minute)})
		}
		if err := manifest.Write(filepath.Join(directory, activityBatchFile(device, 1)), batch); err != nil {
			t.Fatal(err)
		}
	}
	indexedActivity(t, d, entry.ID, 0)
	// A device that has another name by now is called by that one.
	renamed := "device-name-" + strings.TrimSuffix(strings.Repeat("OOOOOOO-", 8), "-") + ".json"
	if err := manifest.Write(filepath.Join(directory, renamed), "Meeting room"); err != nil {
		t.Fatal(err)
	}
	for limit, want := range map[int]string{-1: "", 3: "Studio 5.txt, Meeting room 20.txt, Studio 50.txt", 50: "Studio 5.txt, Meeting room 20.txt, Studio 50.txt, Meeting room 90.txt"} {
		report, err := d.RecentChanges(entry.ID, limit)
		if err != nil || report.Indexing || report.Changes == nil {
			t.Fatalf("limit %d: %+v, %v", limit, report, err)
		}
		var got []string
		for _, change := range report.Changes {
			got = append(got, change.Device+" "+change.Path)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("limit %d: got %v, want %s", limit, got, want)
		}
	}
}

func activityTestDevice(t *testing.T, profile string) string {
	t.Helper()
	identity, _, err := createCertificate()
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(identity.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(profile, "key.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})))
	putFixture(t, filepath.Join(profile, "cert.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: identity.Certificate[0]})))
	return activityDeviceID(identity.Certificate[0])
}

func TestPendingActivityPreservesRecordedVersions(t *testing.T) {
	a := startActivity(t, 1)
	device, directory, projectID := a.deviceID, a.manifestDir, a.projectID
	seen := ActivityFile{FolderID: a.project.Folders[0].ID, Folder: "Shared", Path: "notes.txt", Time: time.Now().UTC(),
		Comparison: "text", Before: activityHash([]byte("old"), activityBlockSize), After: activityHash([]byte("new"), activityBlockSize)}
	log, err := os.Stat(a.profileFile(activityAuditFile))
	if err != nil {
		t.Fatal(err)
	}
	// Earlier versions store only the physical offset.
	next := activityCursor{Offset: log.Size(), HistoryStart: time.Now().UTC()}
	pending := activityPublication{Start: 10, Next: next, Batch: ProjectContributor{DeviceID: device, Files: []ActivityFile{seen}}}
	for range 2 {
		// The second pass represents interruption after publishing the report
		// and cursor, but before clearing the private pending record.
		if err := manifest.Write(a.profileFile("activity-pending.json"), pending); err != nil {
			t.Fatal(err)
		}
		a.publish()
	}
	seen.AuthorVerified = true
	if history := a.history(0, "notes.txt"); len(history) != 1 || history[0] != seen {
		t.Fatalf("retried report: %+v", history)
	}
	var saved activityCursor
	if ok, err := manifest.Read(a.profileFile("activity-cursor.json"), &saved); !ok || err != nil || saved.position() != log.Size() {
		t.Fatalf("retried cursor: %+v, %v", saved, err)
	}
	name := "activity-" + device + "-00000000000000000010.json"
	var batch activityBatch
	if ok, err := manifest.Read(filepath.Join(directory, name), &batch); err != nil || !ok {
		t.Fatal(err)
	}
	if _, ok := batch.verify(strings.Repeat("b", 32), name); ok {
		t.Fatal("signature accepted for another project")
	}
	batch.Name = "changed"
	if _, ok := batch.verify(projectID, name); ok {
		t.Fatal("modified authorship accepted")
	}
}

func TestActivityResumeRechecksReservedPaths(t *testing.T) {
	profile := t.TempDir()
	directory := filepath.Join(profile, "manifest")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	project := strings.Repeat("a", 32)
	journal := newActivityJournal(directory, project)
	device := activityTestDevice(t, profile)
	name := "activity-" + device + "-00000000000000000000.json"
	file := ActivityFile{FolderID: project + "-01", Folder: "Shared", Path: "Samples~/guide.md", Time: time.Now().UTC()}
	private := file
	private.Path = "nested/.Env.local"
	batch := activityBatch{ProjectContributor: ProjectContributor{DeviceID: device, Files: []ActivityFile{private, file}}}
	if err := batch.sign(profile, project, name); err != nil {
		t.Fatal(err)
	}
	pending := activityPublication{Next: activityCursor{Offset: 10}, Batch: batch.ProjectContributor,
		Certificate: batch.Certificate, Signature: batch.Signature}
	if err := manifest.Write(journal.pendingPath, pending); err != nil {
		t.Fatal(err)
	}
	if err := journal.resume(device); err != nil {
		t.Fatalf("resuming older signed batch: %v", err)
	}
	var published activityBatch
	if found, err := manifest.Read(filepath.Join(directory, name), &published); err != nil || !found {
		t.Fatalf("read published batch: %v", err)
	}
	hidden := private
	hidden.Path = ""
	if verified, _ := published.verify(project, name); !verified || !slices.Equal(published.Files, []ActivityFile{hidden, file}) {
		t.Fatalf("expected a signed report without the private name: %+v", published.Files)
	}
	pending = activityPublication{Start: 10, Next: activityCursor{Offset: 20},
		Batch: ProjectContributor{DeviceID: device, Files: []ActivityFile{private}}}
	if err := manifest.Write(journal.pendingPath, pending); err != nil {
		t.Fatal(err)
	}
	if err := journal.resume(device); err != nil {
		t.Fatalf("resuming private batch: %v", err)
	}
	published = activityBatch{}
	if found, err := manifest.Read(filepath.Join(directory, activityBatchFile(device, 10)), &published); err != nil || !found ||
		!slices.Equal(published.Files, []ActivityFile{hidden}) {
		t.Fatalf("published a private name: %+v, %v", published.Files, err)
	}
	var cursor activityCursor
	if _, err := manifest.Read(journal.cursorPath, &cursor); err != nil || cursor.Offset != 20 {
		t.Fatalf("private batch stalled the audit log: %+v, %v", cursor, err)
	}
}
