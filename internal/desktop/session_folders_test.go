package desktop

import (
	"encoding/json"
	"errors"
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

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/recycle"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

// fakeEngine answers the few Syncthing requests that configure folders and
// devices, and keeps the resulting configuration.
type fakeEngine struct {
	*httptest.Server
	mu       sync.Mutex
	folders  map[string]map[string]any
	devices  []map[string]any
	status   map[string]map[string]any
	failed   []pullFailure             // What no folder could receive.
	files    map[string]map[string]any // What the index has of a file, by its name.
	seen     map[string]any
	busy     []string // Endpoints that do not answer in time.
	waits    int      // How often somebody waited for them.
	silent   string   // An endpoint that does not answer.
	failing  string   // A request that is refused.
	broken   bool     // Answers nothing.
	stop     func()   // Ends the session that was opened last.
	requests []string
}

func startFakeEngine(t *testing.T) *fakeEngine {
	t.Helper()
	fake := &fakeEngine{folders: map[string]map[string]any{}, status: map[string]map[string]any{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.Close)
	return fake
}

func (fake *fakeEngine) isBusy(r *http.Request) bool {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if !slices.Contains(fake.busy, strings.TrimPrefix(r.URL.Path, "/rest/")) {
		return false
	}
	fake.waits++
	return true
}

func (fake *fakeEngine) serve(w http.ResponseWriter, r *http.Request) {
	endpoint := strings.TrimPrefix(r.URL.Path, "/rest/")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if endpoint == fake.silent {
		panic(http.ErrAbortHandler)
	}
	if fake.broken {
		http.Error(w, "broken", http.StatusInternalServerError)
		return
	}
	if r.Method != http.MethodGet {
		request := r.Method + " " + endpoint
		if query := r.URL.Query().Get("folder"); query != "" {
			request += " " + query
		}
		fake.requests = append(fake.requests, request)
		if request == fake.failing {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	var reply any = map[string]any{}
	id := strings.TrimPrefix(endpoint, "config/folders/")
	switch {
	case endpoint == "config/folders" && r.Method == http.MethodPut:
		var folders []map[string]any
		_ = json.NewDecoder(r.Body).Decode(&folders)
		for _, folder := range folders {
			fake.folders[folder["id"].(string)] = folder
		}
	case endpoint == "config/folders":
		folders := []map[string]any{}
		for _, folder := range fake.folders {
			folders = append(folders, folder)
		}
		reply = folders
	case id != endpoint && r.Method == http.MethodPatch:
		_ = json.NewDecoder(r.Body).Decode(&map[string]any{})
	case id != endpoint && r.Method == http.MethodDelete:
		delete(fake.folders, id)
	case endpoint == "config/devices":
		reply = fake.devices
	case strings.HasPrefix(endpoint, "config/devices/") && r.Method == http.MethodPatch:
		var change struct{ Addresses []string }
		_ = json.NewDecoder(r.Body).Decode(&change)
		for _, device := range fake.devices {
			if device["deviceID"] == strings.TrimPrefix(endpoint, "config/devices/") {
				device["addresses"] = change.Addresses
			}
		}
	case endpoint == "db/status":
		reply = map[string]any{"state": "idle"}
		if status := fake.status[r.URL.Query().Get("folder")]; status != nil {
			reply = status
		}
	case endpoint == "folder/errors":
		reply = map[string]any{"errors": fake.failed}
	case endpoint == "db/file" && fake.files != nil:
		known := fake.files[r.URL.Query().Get("file")]
		if known == nil {
			http.Error(w, "No such object in the index", http.StatusNotFound)
			return
		}
		reply = known
	case endpoint == "stats/device":
		reply = fake.seen
	case endpoint == "system/shutdown":
		fake.stop()
	}
	_ = json.NewEncoder(w).Encode(reply)
}

func (fake *fakeEngine) sent() []string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	sent := fake.requests
	fake.requests = nil
	return sent
}

// openFakeSession connects a registered project to the fake engine as if its
// process were running.
func openFakeSession(t *testing.T, d *Desktop, fake *fakeEngine, entry projects.Entry) *App {
	t.Helper()
	session := &syncSession{
		url: fake.URL, client: &http.Client{Transport: impatientClient{fake.Client().Transport, fake.isBusy}}, projectID: entry.Project.ID, role: entry.Role,
		manifestDir: d.projectManifestDir(entry), done: make(chan struct{}),
	}
	ws := &App{active: &entry, store: d.registry(), engine: &syncEngine{root: d.root, ignoreTemplate: d.ignoreTemplate, active: session, activityIndexes: &d.activityIndexes}}
	d.sessions[entry.ID] = ws
	stop := sync.OnceFunc(func() { close(session.done) })
	fake.stop = stop
	t.Cleanup(func() {
		stop()
		delete(d.sessions, entry.ID)
	})
	return ws
}

func saveTestProject(t *testing.T, d *Desktop, folders ...string) projects.Entry {
	t.Helper()
	project, err := projects.New("Example", folders)
	if err != nil {
		t.Fatal(err)
	}
	entry := projects.Entry{ID: project.ID, Project: project, Role: "host"}
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	if entry, err = d.registry().Read(entry.ID); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestReplacedFilesAreNotHeldBack(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	if err := openFakeSession(t, d, fake, entry).engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	folder := fake.folders[entry.Project.Folders[0].ID]
	if folder["fsWatcherDelayS"] == nil || folder["fsWatcherTimeoutS"] != folder["fsWatcherDelayS"] {
		t.Fatal(folder)
	}
	// Syncthing deletes the oldest conflict copy after ten by default.
	control := fake.folders[entry.Project.ID+"-manifest"]
	if folder["maxConflicts"] != float64(maxConflictCopies) || control == nil || control["maxConflicts"] != nil {
		t.Fatal(folder, control)
	}
}

func TestMissingFolderLeavesProjectRunning(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	present, missing := t.TempDir(), filepath.Join(t.TempDir(), "unplugged")
	if err := os.Mkdir(missing, 0700); err != nil {
		t.Fatal(err)
	}
	entry := saveTestProject(t, d, present, missing)
	presentID, missingID := entry.Project.Folders[0].ID, entry.Project.Folders[1].ID
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	ws := openFakeSession(t, d, fake, entry)

	// The engine would create the directory of a folder that it does not know.
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	if fake.folders[missingID] != nil || fake.folders[presentID]["paused"] != false {
		t.Fatalf("unexpected folders: %v", fake.folders)
	}
	// A folder that it does know keeps its index and stays paused.
	fake.folders[missingID] = map[string]any{"id": missingID, "path": missing, "paused": false}
	fake.sent()
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	if fake.folders[missingID]["paused"] != true || !slices.Equal(fake.sent(), []string{"PUT config/folders"}) {
		t.Fatalf("missing folder was not kept paused: %v", fake.folders[missingID])
	}
	state, err := d.Status(entry.ID)
	if err != nil || !state.Sync.Running || len(state.Sync.Folders) != 2 {
		t.Fatalf("project is not running: %+v, %v", state, err)
	}
	if got := state.Sync.Folders[1]; got.State != "missing" || got.Error != errFolderMissing.Error() {
		t.Fatalf("missing folder shows %+v", got)
	}
	d.refreshSession(entry.ID, ws)
	if list, err := d.Projects(); err != nil || list.States[entry.ID] != stateError {
		t.Fatalf("missing folder needs no attention: %+v, %v", list, err)
	}

	// It resumes by itself once the directory is back.
	if err := os.Mkdir(missing, 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 { // A slow disk can keep the first check waiting for too long.
		ws.healthChecked = time.Time{}
		d.refreshSession(entry.ID, ws)
	}
	if fake.folders[missingID]["paused"] != false {
		t.Fatal("returned folder is still paused")
	}
	if _, err := os.Stat(filepath.Join(missing, ".stignore")); err != nil {
		t.Fatal("returned folder syncs without the protected ignore rules", err)
	}
	if list, err := d.Projects(); err != nil || list.States[entry.ID] != stateAlone {
		t.Fatalf("project still needs attention: %+v, %v", list, err)
	}
}

// The folder can also be moved or unplugged while the project runs.
func TestFolderDisappearsWhileSyncing(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	present, folder := t.TempDir(), filepath.Join(t.TempDir(), "assets")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	entry := saveTestProject(t, d, present, folder)
	id := entry.Project.Folders[1].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	check := func(state string, requests ...string) {
		t.Helper()
		fake.sent()
		for range 2 {
			ws.healthChecked = time.Time{}
			d.refreshSession(entry.ID, ws)
		}
		status, err := d.Status(entry.ID)
		if err != nil || status.Sync.Folders[1].State != state {
			t.Fatalf("folder shows %+v, %v; want %s", status.Sync.Folders, err, state)
		}
		if got := fake.sent(); !slices.Equal(got, requests) {
			t.Fatalf("requests %v, want %v", got, requests)
		}
	}
	check("idle")
	if err := os.Rename(folder, folder+" moved"); err != nil {
		t.Fatal(err)
	}
	fake.status[id] = map[string]any{"state": "error", "error": "folder path missing"}
	check("missing", "PUT config/folders")
	if fake.folders[id]["paused"] != true || fake.folders[id]["path"] != folder {
		t.Fatalf("the index is not kept: %v", fake.folders[id])
	}
	if err := os.Rename(folder+" moved", folder); err != nil {
		t.Fatal(err)
	}
	delete(fake.status, id)
	check("idle", "PUT config/folders")

	// The directory of a folder whose rules cannot be prepared is still there.
	rules := filepath.Join(folder, ".stignore")
	if err := errors.Join(os.Remove(rules), os.Mkdir(rules, 0700)); err != nil {
		t.Fatal(err)
	}
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	check("error")
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	check("idle", "PUT config/folders")
}

// Windows can wait many seconds for a drive that is away.
func TestSlowFolderDoesNotHoldTheProject(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	id := entry.Project.Folders[0].ID
	fake.status[id] = map[string]any{"state": "error", "error": "folder marker missing"}
	fake.sent()
	look := &folderLook{session: ws.engine.active, done: make(chan struct{}), changed: true}
	ws.folderLook = look
	refresh := func() {
		ws.healthChecked = time.Time{}
		d.refreshSession(entry.ID, ws)
	}
	usual := folderLookWait
	t.Cleanup(func() { folderLookWait = usual })
	folderLookWait = time.Millisecond
	if refresh(); ws.folderLook != look || len(fake.sent()) != 0 {
		t.Fatalf("look %p of %p does not go on", ws.folderLook, look)
	}
	folderLookWait = usual
	close(look.done)
	if refresh(); ws.folderLook != nil || !slices.Equal(fake.sent(), []string{"PUT config/folders", "POST db/scan " + id}) {
		t.Fatal("ignored what the look found")
	}
	delete(fake.status, id)
	// A look that outlives its session says nothing about the next one.
	ws.folderLook = &folderLook{session: &syncSession{}, done: make(chan struct{}), changed: true}
	if refresh(); ws.folderLook != nil || len(fake.sent()) != 0 {
		t.Fatal("used a look of an earlier session")
	}
}

// Sync goes on where it stopped if the directory itself was moved. Its missing
// files are deletions then, and nothing else has to be compared.
func TestRelocateMovedFolder(t *testing.T) {
	if _, err := recycle.Identity(t.TempDir()); err != nil {
		t.Skip("this system does not recognize a moved directory:", err)
	}
	for name, open := range map[string]bool{"running project": true, "stopped project": false} {
		t.Run(name, func(t *testing.T) {
			d, fake := testDesktop(t), startFakeEngine(t)
			base := t.TempDir()
			place := func(name string) string { return filepath.Join(base, name) }
			if err := os.MkdirAll(filepath.Join(place("old"), ".stfolder"), 0700); err != nil {
				t.Fatal(err)
			}
			entry := saveTestProject(t, d, place("old"))
			id := entry.Project.Folders[0].ID
			ws := openFakeSession(t, d, fake, entry)
			configure := func(project projects.Project) {
				t.Helper()
				if err := ws.engine.configure(project); err != nil {
					t.Fatal(err)
				}
			}
			configure(entry.Project)
			if err := errors.Join(os.Rename(place("old"), place("new")), os.Mkdir(place("copy"), 0700)); err != nil {
				t.Fatal(err)
			}
			if d.IsMovedFolder(entry.ID, id, place("copy")) || d.IsMovedFolder(entry.ID, id, place("old")) || !d.IsMovedFolder(entry.ID, id, place("new")) {
				t.Fatal("did not recognize the moved folder")
			}
			relocate := func(name string, want ...string) {
				t.Helper()
				fake.sent()
				if !open {
					delete(d.sessions, entry.ID)
				}
				state, err := d.RelocateFolder(entry.ID, id, place(name))
				if err != nil {
					t.Fatal(err)
				}
				if !open {
					configure(state.Entry.Project) // At the next start.
				}
				if got := fake.sent(); !slices.Equal(got, want) || fake.folders[id]["path"] != place(name) || fake.folders[id]["paused"] != false {
					t.Fatalf("%s: requests %v, folder %v", name, got, fake.folders[id])
				}
			}
			relocate("new", "PUT config/folders")
			dropped := []string{"PATCH config/folders/" + id, "DELETE config/folders/" + id, "PUT config/folders"}
			relocate("copy", dropped...)
			// The index describes the copy now.
			relocate("new", dropped...)
		})
	}
}

// The app can end after the engine dropped an index and before it has another.
func TestInterruptedRelocationForgetsTheFormerFolder(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Dir(d.projectManifestDir(entry))
	_, unsupported := recycle.Identity(profile)
	identities, err := readFolderIdentities(profile)
	if err != nil || unsupported == nil && identities.known[id].Identity == "" {
		t.Fatalf("did not remember the folder: %v, %v", identities, err)
	}
	session := ws.engine.active
	folders, err := session.readFolders()
	if err != nil {
		t.Fatal(err)
	}
	fake.failing = "DELETE config/folders/" + id
	wanted := syncFolderPaths{id: t.TempDir(), entry.Project.ID + "-manifest": session.manifestDir}
	if err := session.removeObsoleteFolders(folders, wanted, identities, false); err == nil {
		t.Fatal("ignored a failed request")
	}
	if identities, err = readFolderIdentities(profile); err != nil || identities.known[id].Identity != "" {
		t.Fatalf("the former folder still counts as the one that the index describes: %v, %v", identities, err)
	}
	if unsupported != nil {
		return
	}
	// The index does not count at the former place either.
	fake.failing = ""
	fake.sent()
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	if got, want := fake.sent(), []string{"PATCH config/folders/" + id, "DELETE config/folders/" + id, "PUT config/folders"}; !slices.Equal(got, want) {
		t.Fatalf("requests %v, want %v", got, want)
	}
}

// Without them, nothing would notice that another directory is in a folder's place.
func TestIdentitiesOfManyFoldersAreRead(t *testing.T) {
	profile := t.TempDir()
	identities, err := readFolderIdentities(profile)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		identities.known[fmt.Sprintf("%032d-%024d", 1, i)] = indexedDirectory{Path: filepath.Join(profile, strings.Repeat("folder", 40)), Identity: strings.Repeat("0", 64)}
	}
	if err := identities.startOver("another"); err != nil {
		t.Fatal(err)
	}
	if again, err := readFolderIdentities(profile); err != nil || !maps.Equal(again.known, identities.known) {
		t.Fatalf("read %d of %d identities, %v", len(again.known), len(identities.known), err)
	}
	// An error stops the sync. Missing identities do not.
	if err := os.WriteFile(identities.file, make([]byte, 5<<20), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readFolderIdentities(profile); err == nil {
		t.Fatal("a file that is too large counts as missing")
	}
}

// A restored backup or another disk can take the place of a folder. The files
// missing there would count as deleted.
func TestReplacedFolderWaitsForAPerson(t *testing.T) {
	if _, err := recycle.Identity(t.TempDir()); err != nil {
		t.Skip("this system does not recognize a replaced directory:", err)
	}
	d, fake := testDesktop(t), startFakeEngine(t)
	base := t.TempDir()
	place := func(name string) string { return filepath.Join(base, name) }
	for _, name := range []string{"Project", "backup", "older backup"} {
		if err := os.MkdirAll(filepath.Join(place(name), ".stfolder"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	replace := func(with, former string) {
		t.Helper()
		if err := errors.Join(os.Rename(place("Project"), place(former)), os.Rename(place(with), place("Project"))); err != nil {
			t.Fatal(err)
		}
	}
	entry := saveTestProject(t, d, place("Project"))
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	check := func(state string, requests ...string) {
		t.Helper()
		fake.sent()
		for range 2 {
			ws.healthChecked = time.Time{}
			d.refreshSession(entry.ID, ws)
		}
		status, err := d.Status(entry.ID)
		if err != nil || status.Sync.Folders[0].State != state || (status.halted() == "") != (state == "idle") {
			t.Fatalf("folder shows %+v, %v; want %s", status.Sync.Folders, err, state)
		}
		if got := fake.sent(); !slices.Equal(got, requests) {
			t.Fatalf("requests %v, want %v", got, requests)
		}
		if folder := fake.folders[id]; folder["paused"] != (state != "idle") || folder["path"] != place("Project") {
			t.Fatalf("the engine has %v", folder)
		}
	}
	check("idle")
	replace("backup", "original")
	// Until the next look, the engine is not asked to read it either: neither
	// because the folder had lost its marker, nor for a result or a reconnect.
	done := make(chan struct{})
	close(done)
	ws.folderLook, ws.healthChecked = &folderLook{session: ws.engine.active, done: done}, time.Time{}
	fake.status[id] = map[string]any{"state": "error", "error": "folder marker missing"}
	d.refreshSession(entry.ID, ws)
	d.handoffSession(&taskWorkspace{entry: entry, folder: entry.Project.Folders[0]}).Published(place("Project"), "handoffs/result")
	if err := ws.engine.scanFolders(); err == nil || ws.engine.active.handoffScans.running || len(fake.sent()) != 0 {
		t.Fatal("the engine reads another directory: ", err)
	}
	delete(fake.status, id)
	check("unrecognized", "PUT config/folders")
	if status, err := d.Status(entry.ID); err != nil || status.Sync.Folders[0].Error != errFolderReplaced.Error() {
		t.Fatalf("the reason is missing: %+v, %v", status, err)
	}
	// The engine can create a directory after a start has found the folder missing.
	if err := ws.engine.configureFolders(entry.Project, []string{}, false); err != nil || ws.engine.active.unavailable[id] != errFolderMissing.Error() {
		t.Fatalf("the folder is unavailable for %q, %v", ws.engine.active.unavailable[id], err)
	}
	check("unrecognized", "PUT config/folders")
	// It resumes by itself once the original is back.
	replace("original", "backup")
	check("idle", "PUT config/folders")

	dropped := []string{"PATCH config/folders/" + id, "DELETE config/folders/" + id, "PUT config/folders"}
	replace("backup", "original")
	check("unrecognized", "PUT config/folders")
	if d.IsMovedFolder(entry.ID, id, place("Project")) || !d.IsMovedFolder(entry.ID, id, place("original")) {
		t.Fatal("took another folder for the original")
	}
	// If a change to a third place fails, nobody has chosen what is here now.
	fake.failing = "DELETE config/folders/" + id
	if _, err := d.RelocateFolder(entry.ID, id, place("older backup")); err == nil {
		t.Fatal("ignored a failed request")
	}
	fake.failing = ""
	if status, err := d.Status(entry.ID); err != nil || status.Sync.Folders[0].State != "unrecognized" || fake.folders[id]["paused"] != true {
		t.Fatalf("shares a folder that nobody chose: %+v, %v", status.Sync.Folders, err)
	}
	fake.sent()
	if _, err := d.RelocateFolder(entry.ID, id, place("Project")); err != nil {
		t.Fatal(err)
	}
	if got := fake.sent(); !slices.Equal(got, dropped) {
		t.Fatalf("requests %v, want %v", got, dropped)
	}
	check("idle")

	// The same while the project is stopped. Its engine has to start paused.
	delete(d.sessions, entry.ID)
	replace("older backup", "backup")
	profile := filepath.Dir(d.projectManifestDir(entry))
	config := fmt.Sprintf(`<configuration><folder id="%s" path="%s"/></configuration>`, id, escapeXML(place("Project")))
	if err := os.WriteFile(filepath.Join(profile, "config.xml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	starts := func(reason string) {
		t.Helper()
		identities, err := readFolderIdentities(profile)
		if err != nil {
			t.Fatal(err)
		}
		shared := ws.engine.prepareSharedFolders(entry.Project.Folders, identities, nil)
		if shared.unavailable[id] != reason {
			t.Fatalf("folder is unavailable for %q, want %q", shared.unavailable[id], reason)
		}
		loaded, err := readProfileConfig(profile)
		if err != nil || !loaded.stale(entry.Project.ID, d.projectManifestDir(entry), &shared) {
			t.Fatal("the engine starts with the former index", err)
		}
	}
	starts(errFolderReplaced.Error())
	// The app can end before it has saved the choice of another place.
	if err := chooseDirectory(profile, id, place("original")); err != nil {
		t.Fatal(err)
	}
	starts(errFolderReplaced.Error())
	if state, err := d.RelocateFolder(entry.ID, id, place("Project")); err != nil || state.Entry == nil {
		t.Fatalf("could not choose the folder: %+v, %v", state, err)
	}
	starts("")
	if got := fake.sent(); len(got) != 0 {
		t.Fatalf("a stopped engine got %v", got)
	}
	if err := ws.engine.configure(entry.Project); err != nil { // At the next start.
		t.Fatal(err)
	}
	if got := fake.sent(); !slices.Equal(got, dropped) {
		t.Fatalf("requests %v, want %v", got, dropped)
	}
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	if got := fake.sent(); !slices.Equal(got, []string{"PUT config/folders"}) {
		t.Fatalf("started over again: %v", got)
	}
}

// A person can lead a folder to another place while its path stays the same.
func TestLinkInPlaceOfAFolderWaitsForAPerson(t *testing.T) {
	if _, err := recycle.Identity(t.TempDir()); err != nil {
		t.Skip("this system does not recognize a replaced directory:", err)
	}
	d, fake := testDesktop(t), startFakeEngine(t)
	base := t.TempDir()
	folder, copied := filepath.Join(base, "Project"), filepath.Join(base, "Copy")
	for _, path := range []string{folder, copied} {
		if err := os.MkdirAll(filepath.Join(path, ".stfolder"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	entry := saveTestProject(t, d, folder)
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(base, "Moved")
	if err := os.Rename(folder, moved); err != nil {
		t.Fatal(err)
	}
	for _, link := range []struct{ target, reason string }{{copied, errFolderReplaced.Error()}, {moved, ""}} {
		testlink.Directory(t, folder, link.target)
		if err := ws.engine.configure(entry.Project); err != nil {
			t.Fatal(err)
		}
		if got := ws.engine.active.unavailable[id]; got != link.reason {
			t.Fatalf("a link to %s: %q, want %q", link.target, got, link.reason)
		}
		if err := os.Remove(folder); err != nil {
			t.Fatal(err)
		}
	}
	if slices.Contains(fake.sent(), "DELETE config/folders/"+id) {
		t.Fatal("dropped the index without asking")
	}
}

// The root of a drive cannot be shared. The engine must not go on reading a folder
// whose path leads there by now, because it still has the former index.
func TestFolderThatLeadsToADriveWaits(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	base := t.TempDir()
	folder, moved := filepath.Join(base, "Project"), filepath.Join(base, "Moved")
	if err := os.MkdirAll(filepath.Join(folder, ".stfolder"), 0700); err != nil {
		t.Fatal(err)
	}
	entry := saveTestProject(t, d, folder)
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	look := func(paused bool, want ...string) {
		t.Helper()
		fake.sent()
		for range 2 {
			ws.healthChecked = time.Time{}
			d.refreshSession(entry.ID, ws)
		}
		state, err := d.Status(entry.ID)
		if err != nil || !state.Sync.Running || state.Sync.Error != "" || fake.folders[id]["paused"] != paused {
			t.Fatalf("project shows %+v, %v, the engine has %v", state.Sync, err, fake.folders[id])
		}
		if shown := state.Sync.Folders[0]; paused && (shown.State != "error" || !strings.HasPrefix(shown.Error, "이 경로는 공유할 수 없습니다")) {
			t.Fatalf("folder shows %+v", shown)
		}
		if sent := fake.sent(); !slices.Equal(sent, want) {
			t.Fatalf("the engine got %q, want %q", sent, want)
		}
	}
	if err := os.Rename(folder, moved); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, folder, filepath.VolumeName(base)+string(filepath.Separator))
	look(true, "PUT config/folders")
	look(true)
	if err := errors.Join(os.Remove(folder), os.Rename(moved, folder)); err != nil {
		t.Fatal(err)
	}
	look(false, "PUT config/folders") // With its index.
}

// A link can lead a folder into one of another project as well, also if the
// folder itself was moved there.
func TestLinkIntoAnotherProjectStopsSync(t *testing.T) {
	for _, moved := range []bool{false, true} {
		d, fake := testDesktop(t), startFakeEngine(t)
		folder, shared := filepath.Join(t.TempDir(), "Project"), t.TempDir()
		if err := os.MkdirAll(filepath.Join(folder, ".stfolder"), 0700); err != nil {
			t.Fatal(err)
		}
		entry := saveTestProject(t, d, folder)
		other, err := projects.New("Other", []string{shared})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.registry().Save(projects.Entry{ID: other.ID, Project: other, Role: "host"}); err != nil {
			t.Fatal(err)
		}
		ws := openFakeSession(t, d, fake, entry)
		if err := ws.engine.configure(entry.Project); err != nil {
			t.Fatal(err)
		}
		if moved {
			shared = filepath.Join(shared, "Project")
			err = os.Rename(folder, shared)
		} else {
			err = os.RemoveAll(folder)
			// A remote screen asks the engine too, which can be busy.
			ws.viewers = map[string]desktopViewer{"screen": {}}
			fake.busy = []string{"system/connections"}
		}
		if err != nil {
			t.Fatal(err)
		}
		testlink.Directory(t, folder, shared)
		for range 2 { // The reason stays after the next look.
			ws.healthChecked = time.Time{}
			d.refreshSession(entry.ID, ws)
		}
		if state, err := d.Status(entry.ID); err != nil || state.Sync.Running || !strings.Contains(state.Sync.Error, projects.ErrFolderOwned.Error()) {
			t.Fatalf("moved %v: project shows %+v, %v", moved, state.Sync, err)
		}
	}
}

// Another project can get the directory of a folder while its link is away.
func TestFolderTakenWhileAwayStopsSync(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	folder, assets := filepath.Join(t.TempDir(), "Project"), t.TempDir()
	testlink.Directory(t, folder, assets)
	entry := saveTestProject(t, d, folder)
	ws := openFakeSession(t, d, fake, entry)
	if err := errors.Join(os.Mkdir(filepath.Join(assets, ".stfolder"), 0700), ws.engine.configure(entry.Project)); err != nil {
		t.Fatal(err)
	}
	// The project is opened again while the link is away.
	if err := errors.Join(os.Remove(folder), ws.engine.configure(entry.Project)); err != nil {
		t.Fatal(err)
	}
	other, err := projects.New("Other", []string{assets})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.registry().Save(projects.Entry{ID: other.ID, Project: other, Role: "host"}); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, folder, assets)
	for range 2 {
		ws.healthChecked = time.Time{}
		d.refreshSession(entry.ID, ws)
	}
	if state, err := d.Status(entry.ID); err != nil || state.Sync.Running || !strings.Contains(state.Sync.Error, projects.ErrFolderOwned.Error()) {
		t.Fatalf("project shows %+v, %v", state.Sync, err)
	}
}

// A folder can come back, or its link can lead elsewhere, after the check for other
// projects. The engine gets it only after the next check.
func TestEngineGetsOnlyCheckedPlaces(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	link, first, second := filepath.Join(t.TempDir(), "Project"), t.TempDir(), t.TempDir()
	testlink.Directory(t, link, first)
	entry := saveTestProject(t, d, link)
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	_, before := reachable(entry.Project.Folders)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	_, away := reachable(entry.Project.Folders)
	testlink.Directory(t, link, second)
	for _, places := range [][]string{before, away} {
		if err := ws.engine.configureFolders(entry.Project, places, false); err != nil || fake.folders[id]["paused"] != true {
			t.Fatalf("checked %q, the engine has %v, %v", places, fake.folders[id], err)
		}
	}
	for range 2 {
		ws.healthChecked = time.Time{}
		d.refreshSession(entry.ID, ws)
	}
	if folder := fake.folders[id]; folder["paused"] != false || !samePlace(folder["path"].(string), second) {
		t.Fatalf("after the next check, the engine has %v", folder)
	}
}

// Syncthing creates the directory of every paused folder when it starts. A folder
// that was moved away could then not be put back.
func TestFolderMovedWhileClosedCanComeBack(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	d, parent := testDesktop(t), filepath.Join(t.TempDir(), "team")
	folder, other := filepath.Join(parent, "assets"), filepath.Join(parent, "sounds")
	if err := errors.Join(os.MkdirAll(folder, 0700), os.Mkdir(other, 0700)); err != nil {
		t.Fatal(err)
	}
	created, err := createTestProject(d, "Render", []string{folder, other}, binary)
	if err != nil {
		t.Fatal(err)
	}
	id := created.Entry.ID
	for _, moved := range []string{folder, parent} {
		d.StopProject(id)
		if err := os.Rename(moved, moved+"-moved"); err != nil {
			t.Fatal(err)
		}
		for range 2 { // The second time, the engine has the folder paused already.
			d.StopProject(id)
			if state, err := d.OpenProject(id, binary); err != nil || state.Sync.Folders[0].State != "missing" {
				t.Fatalf("project shows %+v, %v", state.Sync, err)
			}
		}
		if err := os.Rename(moved+"-moved", moved); err != nil {
			t.Fatal(err)
		}
		ws := d.lookup(id)
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
			ws.healthChecked = time.Time{}
			d.refreshSession(id, ws)
			state, err := d.Status(id)
			if err == nil && !slices.ContainsFunc(state.Sync.Folders, func(folder FolderStatus) bool { return folder.State != "idle" }) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("project shows %+v, %v", state.Sync, err)
			}
		}
	}
}

// Neither a link to a drive that is away nor the link of a project that does not
// run leads a folder of this one into another.
func TestLinksThatLeaveSyncRunning(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	base := t.TempDir()
	place := func(parts ...string) string { return filepath.Join(append([]string{base}, parts...)...) }
	game, assets, other := place("Game"), place("Game", "Assets"), place("Other")
	if err := errors.Join(os.Mkdir(game, 0700), os.Mkdir(other, 0700), os.MkdirAll(place("drive", "Assets"), 0700)); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, assets, place("drive", "Assets"))
	entry := saveTestProject(t, d, game, assets)
	unplugged := func(away bool) {
		t.Helper()
		from, to := place("drive"), place("unplugged")
		if !away {
			from, to = to, from
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	unplugged(true)
	starting := &App{store: d.registry(), engine: &syncEngine{root: d.root}}
	if _, err := starting.OpenProject(entry.ID, place("absent.exe")); !errors.Is(err, errEngineMissing) {
		t.Fatal("does not get as far as the engine: ", err)
	}
	unplugged(false)
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		for _, away := range []bool{true, false} {
			unplugged(away)
			for range 2 {
				ws.healthChecked = time.Time{}
				d.refreshSession(entry.ID, ws)
			}
			state, err := d.Status(entry.ID)
			first, second := fake.folders[entry.Project.Folders[0].ID], fake.folders[entry.Project.Folders[1].ID]
			if err != nil || !state.Sync.Running || first["paused"] != false || second["paused"] != away {
				t.Fatalf("away %v: %+v, %v; the engine has %v and %v", away, state.Sync, err, first, second)
			}
		}
	}
	check()
	if _, err := recycle.Identity(base); err != nil {
		return // This system cannot tell that the folder is still the same one.
	}
	project, err := projects.New("Other", []string{other})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.registry().Save(projects.Entry{ID: project.ID, Project: project, Role: "host"}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(other), os.Mkdir(filepath.Join(game, ".stfolder"), 0700), os.Mkdir(place("drive", "Assets", ".stfolder"), 0700)); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, other, game)
	check()
}

// Files can be missing together with the marker, so creating it again could
// delete them everywhere. Choosing the folder again brings them back.
func TestFolderWithoutMarkerStartsOver(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	folder := t.TempDir()
	entry := saveTestProject(t, d, folder)
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	fake.status[id] = map[string]any{"state": "error", "error": "folder marker missing (this indicates potential data loss)"}
	if status, err := d.Status(entry.ID); err != nil || status.Sync.Folders[0].State != "unrecognized" || status.Sync.Folders[0].Error != errFolderUnmarked.Error() {
		t.Fatalf("folder shows %+v, %v", status.Sync.Folders, err)
	}
	fake.sent()
	// The engine can be too busy to answer now. Nobody is asked to do the same again.
	fake.busy = []string{"db/status"}
	state, err := d.RelocateFolder(entry.ID, id, folder)
	if err != nil {
		t.Fatal(err)
	}
	if status := state.Sync.Folders[0]; status.State != "scanning" || status.Error != "" {
		t.Fatalf("a folder that starts over shows %+v", status)
	}
	if got, want := fake.sent(), []string{"PATCH config/folders/" + id, "DELETE config/folders/" + id, "PUT config/folders"}; !slices.Equal(got, want) {
		t.Fatalf("requests %v, want %v", got, want)
	}
}

// An earlier version changes the folder's place in the engine without a note of
// the directory. The one that is on record says nothing about the index then.
func TestFolderMovedByAnEarlierVersionStartsOver(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	fake.folders[id]["path"] = t.TempDir()
	fake.sent()
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	if got, want := fake.sent(), []string{"PATCH config/folders/" + id, "DELETE config/folders/" + id, "PUT config/folders"}; !slices.Equal(got, want) {
		t.Fatalf("requests %v, want %v", got, want)
	}
}

func TestRelocateToAnotherDirectory(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	old, moved := t.TempDir(), t.TempDir()
	entry := saveTestProject(t, d, old)
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	fake.sent()
	state, err := d.RelocateFolder(entry.ID, id, moved)
	if err != nil || state.Entry.Project.Folders[0].Path != moved {
		t.Fatalf("could not choose the new location: %+v, %v", state, err)
	}
	// Files missing from the new directory must not count as deleted.
	want := []string{"PATCH config/folders/" + id, "DELETE config/folders/" + id, "PUT config/folders"}
	if got := fake.sent(); !slices.Equal(got, want) {
		t.Fatalf("kept the old index: %v", got)
	}
	if got := fake.folders[id]["path"]; got != moved {
		t.Fatalf("engine uses %v", got)
	}
	saved, err := d.registry().Read(entry.ID)
	if err != nil || saved.Project.Folders[0].Path != moved || saved.Project.Folders[0].ID != id {
		t.Fatalf("location was not saved: %+v, %v", saved, err)
	}
	if _, err := d.RelocateFolder(entry.ID, id, filepath.Join(moved, "absent")); !errors.Is(err, errFolderMissing) {
		t.Fatalf("accepted a directory that does not exist: %v", err)
	}
}

func TestEditFoldersWhileAnotherIsMissing(t *testing.T) {
	d := testDesktop(t)
	missing := filepath.Join(t.TempDir(), "unplugged")
	entry := saveTestProject(t, d, missing)
	state, err := d.ChangeFolder(entry.ID, t.TempDir(), "")
	if err != nil || len(state.Entry.Project.Folders) != 2 {
		t.Fatalf("a missing folder blocked another one: %+v, %v", state, err)
	}
	if _, err := d.ChangeFolder(entry.ID, filepath.Dir(missing), ""); err == nil {
		t.Fatal("accepted a parent of a missing folder")
	}
	if _, err := d.ChangeFolder(entry.ID, filepath.Join(t.TempDir(), "absent"), ""); !errors.Is(err, errFolderMissing) {
		t.Fatalf("accepted a new folder that does not exist: %v", err)
	}
}

func TestFolderStatusExplainsProblems(t *testing.T) {
	for _, tc := range []struct {
		engine engineFolder
		state  string
		reason string
	}{
		{engineFolder{State: "idle"}, "idle", ""},
		{engineFolder{State: "sync-preparing", NeedTotalItems: 3}, "syncing", ""},
		{engineFolder{State: "scan-waiting"}, "scanning", ""},
		{engineFolder{State: ""}, "scanning", ""},
		{engineFolder{State: "error", Error: "folder path missing"}, "error", errFolderMissing.Error()},
		{engineFolder{State: "error", Error: "folder marker missing (this indicates potential data loss, search docs/forum to get information about how to proceed)"}, "unrecognized", ".stfolder"},
		{engineFolder{State: "error", Error: "insufficient space on disk for database (C:) 0.1 % < 1 %"}, "error", "디스크 공간"},
		{engineFolder{State: "error", Error: "something else"}, "error", "something else"},
	} {
		if got := tc.engine.state(); got != tc.state {
			t.Errorf("%+v: state %q, want %q", tc.engine, got, tc.state)
		}
		if got := tc.engine.problem(); (got == "") != (tc.reason == "") || !strings.Contains(got, tc.reason) {
			t.Errorf("%+v: problem %q", tc.engine, got)
		}
	}
}

// Nobody has to close a program because another PC went away.
func TestOnlyFailuresToSettleAreProblems(t *testing.T) {
	open := pullFailure{"scene.blend", "finishing: replacing: rename: Access is denied."}
	name := pullFailure{"a:b.txt", "name is invalid, contains Windows reserved character"}
	gone := pullFailure{"away.txt", "no connected device has the required version of this file"}
	left := pullFailure{"left.txt", "syncing: finishing: pull: peers who had this file went away, or the file has changed while syncing. will retry later"}
	cut := pullFailure{"cut.mp4", "syncing: finishing: pull: connection closed"}
	locked := pullFailure{"mail.pst", "syncing: finishing: pull: generic error"}
	saved := pullFailure{"saved.txt", "syncing: finishing: file modified but not rescanned; will try again later"}
	changed := pullFailure{"notes", "syncing: delete dir: directory has been deleted on a remote device but contains changed files, scheduling scan"}
	kept := pullFailure{"web", "syncing: delete dir: directory has been deleted on a remote device but contains ignored files (see ignore documentation for (?d) prefix)"}
	full := pullFailure{"film.mov", "syncing: insufficient space in folder Design (/projects/Design): 0.2 % < 1 %"}
	for _, tc := range []struct {
		listed []pullFailure
		total  int
		want   []string
	}{
		{nil, 2, nil},
		{[]pullFailure{gone, left, cut, saved, changed}, 5, nil},
		{[]pullFailure{open}, 1, []string{"1개", "다른 프로그램", "scene.blend"}},
		{[]pullFailure{gone, name, open, left, name}, 5, []string{"1개", "다른 프로그램", "scene.blend"}},
		{[]pullFailure{kept, name, name}, 600, []string{"폴더를 직접 지우세요", "web"}},
		{[]pullFailure{open, open, full}, 3, []string{"디스크 공간"}},
		{[]pullFailure{name, gone}, 2, []string{"1개", "Windows에서 쓸 수 없는 이름", "a:b.txt"}},
		{[]pullFailure{open}, 600, []string{"600개", "scene.blend"}},
		{[]pullFailure{cut, kept}, 2, []string{"폴더를 직접 지우세요", "web"}},
		{[]pullFailure{cut, kept, locked}, 3, []string{"1개", "보내는 PC", "mail.pst"}},
		{[]pullFailure{locked, open}, 2, []string{"1개", "scene.blend"}},
		{[]pullFailure{full}, 1, []string{"디스크 공간"}},
	} {
		got := pullProblem(slices.Clone(tc.listed), tc.total)
		if (got == "") != (tc.want == nil) || slices.ContainsFunc(tc.want, func(part string) bool { return !strings.Contains(got, part) }) {
			t.Errorf("%v of %d: %q, want %v", tc.listed, tc.total, got, tc.want)
		}
	}
}

func TestFolderProblemsReachTheProject(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir(), t.TempDir())
	first, second := entry.Project.Folders[0].ID, entry.Project.Folders[1].ID
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	fake.status[first] = map[string]any{"state": "error", "error": "folder path missing"}
	fake.status[second] = map[string]any{"state": "idle", "pullErrors": 2, "needTotalItems": 2, "watchError": "too many watches"}
	fake.failed = []pullFailure{{"scene.blend", "Access is denied."}, {"scene.png", "Access is denied."}}
	fake.sent()
	for range 2 { // A slow disk can keep the first check waiting for too long.
		ws.healthChecked = time.Time{}
		d.refreshSession(entry.ID, ws)
	}
	// The engine would look again after an hour by itself.
	if got := slices.Compact(fake.sent()); !slices.Equal(got, []string{"POST db/scan " + first}) {
		t.Fatalf("requests: %v", got)
	}
	state, err := d.Status(entry.ID)
	if err != nil || state.Sync.Remaining != 2 || state.Sync.Error != "" {
		t.Fatalf("unexpected state: %+v, %v", state, err)
	}
	if got := state.Sync.Folders[1]; !strings.Contains(got.Error, "2개") || !strings.Contains(got.Error, "scene.blend") || !strings.Contains(got.Warning, "too many watches") {
		t.Fatalf("failed downloads are not explained: %+v", got)
	}
	if list, err := d.Projects(); err != nil || list.States[entry.ID] != stateError {
		t.Fatalf("folder problem needs no attention: %+v, %v", list, err)
	}
	// An engine without the time for an answer has not solved the problem.
	fake.busy = []string{"db/status"}
	if state, err := d.Status(entry.ID); err != nil || state.Sync.Folders[0].State != "missing" && state.Sync.Folders[0].State != "error" || state.halted() == "" {
		t.Fatalf("a busy engine hides the problem: %+v, %v", state.Sync.Folders, err)
	}
	fake.busy = nil
	fake.status[first] = map[string]any{"state": "idle", "sequence": 5}
	fake.status[second] = map[string]any{"state": "idle", "sequence": 7, "watchError": "too many watches"}
	if state, err := d.Status(entry.ID); err != nil || state.Sequence != 12 {
		t.Fatalf("the changes in every folder count: %+v, %v", state, err)
	}
	if list, err := d.Projects(); err != nil || list.States[entry.ID] == stateError || !strings.Contains(list.Reasons[entry.ID], "too many watches") {
		t.Fatalf("the delay is not explained: %+v, %v", list, err)
	}
	// A state that cannot be read any more is not the last one.
	fake.mu.Lock()
	fake.broken = true
	fake.mu.Unlock()
	if state, err := d.Status(entry.ID); err == nil {
		t.Fatalf("read %+v from a broken engine", state)
	}
	if list, err := d.Projects(); err != nil || list.States[entry.ID] != stateUnknown || list.Reasons[entry.ID] != "" {
		t.Fatalf("an unreadable project shows %+v, %v", list, err)
	}
}

func TestBusyEngineIsNotAFailure(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	var folders []string
	for range 6 {
		folders = append(folders, t.TempDir())
	}
	entry := saveTestProject(t, d, folders...)
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	fake.busy = []string{"db/status"}
	state, err := d.Status(entry.ID)
	if err != nil || !state.Sync.Running {
		t.Fatalf("a slow first scan hides the project: %+v, %v", state, err)
	}
	for _, folder := range state.Sync.Folders {
		if folder.State != "scanning" {
			t.Fatalf("folder state = %+v", folder)
		}
	}
	if fake.waits != 1 {
		t.Fatalf("waited %d times for %d folders", fake.waits, len(folders))
	}
	d.refreshSession(entry.ID, ws)
	if failure := d.failures[entry.ID].message; failure != "" {
		t.Fatalf("a slow reply became a failure: %s", failure)
	}
}

func TestPeerIsFollowedToItsNewAddress(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	ws := openFakeSession(t, d, fake, entry)
	peer := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	fake.devices = []map[string]any{{"deviceID": peer, "addresses": []string{"tcp://192.0.2.10:22001"}}}
	const nearby = "colleague"
	session := ws.engine.active
	session.nearby = &nearbyDiscovery{online: map[string]nearbyPresence{
		nearby: {name: "Colleague", address: "192.0.2.77", expires: time.Now().Add(-time.Second)},
	}}
	if err := os.MkdirAll(session.manifestDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := session.writeNearbyTag(peer, nearby); err != nil {
		t.Fatal(err)
	}
	address := func() any { return fake.devices[0]["addresses"] }
	follow := func() error {
		peers, err := ws.engine.connectedPeers()
		return errors.Join(err, ws.engine.followPeers(peers))
	}
	if err := follow(); err != nil || !slices.Equal(address().([]string), []string{"tcp://192.0.2.10:22001"}) {
		t.Fatalf("an expired announcement moved the peer: %v, %v", address(), err)
	}
	presence := session.nearby.online[nearby]
	presence.expires = time.Now().Add(time.Minute)
	session.nearby.online[nearby] = presence
	if err := follow(); err != nil || !slices.Equal(address().([]string), []string{"tcp://192.0.2.77:22001"}) {
		t.Fatalf("peer keeps its old address: %v, %v", address(), err)
	}
}

func TestProjectListWhileOneStarts(t *testing.T) {
	d := testDesktop(t)
	entry := saveTestProject(t, d, t.TempDir())
	ws := &App{engine: &syncEngine{}}
	d.sessions[entry.ID] = ws
	finished := d.markStarting(entry.ID)
	ws.mu.Lock() // OpenProject holds the session until its engine is ready.
	listed := make(chan ProjectList, 1)
	go func() {
		list, _ := d.Projects()
		listed <- list
	}()
	select {
	case list := <-listed:
		if list.States[entry.ID] != stateStarting {
			t.Errorf("starting project is listed as %+v", list)
		}
	case <-time.After(5 * time.Second):
		t.Error("one starting project blocks the list")
	}
	state, err := d.Status(entry.ID)
	if err != nil || !state.Sync.Starting || state.Entry == nil {
		t.Errorf("starting project shows %+v, %v", state, err)
	}
	d.refreshSession(entry.ID, ws) // The monitor must reach the other projects.
	ws.mu.Unlock()
	finished()
	if list, err := d.Projects(); err != nil || list.States[entry.ID] == stateStarting {
		t.Errorf("still starting: %+v, %v", list, err)
	}
}

func TestFailedStartStaysVisible(t *testing.T) {
	d := testDesktop(t)
	entry := saveTestProject(t, d, t.TempDir())
	_, err := d.OpenProject(entry.ID, filepath.Join(t.TempDir(), "absent.exe"))
	if !errors.Is(err, errEngineMissing) || string(MarshalError(err)) != `{"code":"engine-missing"}` {
		t.Fatalf("missing engine is reported as %v", err)
	}
	state, err := d.Status(entry.ID)
	if err != nil || state.Entry == nil || state.Sync.Error != errEngineMissing.Error() {
		t.Fatalf("project does not say why it stopped: %+v, %v", state, err)
	}
	if list, err := d.Projects(); err != nil || list.States[entry.ID] != stateError || list.Reasons[entry.ID] != errEngineMissing.Error() {
		t.Fatalf("failed start needs no attention: %+v, %v", list, err)
	}
	if MarshalError(errors.New("other")) != nil {
		t.Fatal("an ordinary error carries a code")
	}
}

func TestEndedJoinKeepsItsReason(t *testing.T) {
	d := testDesktop(t)
	const id = "0123456789abcdef0123456789abcdef-0123456789abcdef"
	ws, err := d.session(id)
	if err != nil {
		t.Fatal(err)
	}
	ws.waiting, ws.joining = &pendingJoin{}, Join{SpaceID: projects.DefaultSpaceID, Name: "Design"}
	list, err := d.Projects()
	want := []Join{{ID: id, SpaceID: projects.DefaultSpaceID, Name: "Design"}}
	if err != nil || !slices.Equal(list.Joins, want) || list.States[id] != stateWaiting {
		t.Fatalf("waiting join: %+v, %v", list, err)
	}
	ws.waiting = nil
	d.setSessionFailure(id, ws, errAdmissionClosed)
	d.releaseSession(id, ws, true)
	want = []Join{{ID: id, SpaceID: projects.DefaultSpaceID, Name: "Design", Reason: errAdmissionClosed.Error()}}
	if list, err = d.Projects(); err != nil || !slices.Equal(list.Joins, want) || list.States[id] != stateError {
		t.Fatalf("ended join: %+v, %v", list, err)
	}
	d.StopProject(id)
	if list, err = d.Projects(); err != nil || len(list.Joins) != 0 || len(list.States) != 0 {
		t.Fatalf("dismissed join: %+v, %v", list, err)
	}
}
