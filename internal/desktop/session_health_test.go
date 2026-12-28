package desktop

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func TestFolderCheckDoesNotWriteToAnotherProject(t *testing.T) {
	for _, away := range []bool{false, true} {
		t.Run(fmt.Sprintf("link was away %t", away), func(t *testing.T) {
			d, fake := testDesktop(t), startFakeEngine(t)
			link, original, other := filepath.Join(t.TempDir(), "share"), t.TempDir(), t.TempDir()
			testlink.Directory(t, link, original)
			entry := saveTestProject(t, d, link)
			project, err := projects.New("Other", []string{other})
			if err != nil {
				t.Fatal(err)
			}
			if err := d.registry().Save(projects.Entry{ID: project.ID, Role: "host", Project: project}); err != nil {
				t.Fatal(err)
			}
			ws := openFakeSession(t, d, fake, entry)
			if err := ws.engine.configure(entry.Project); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if away {
				if err := ws.engine.configure(entry.Project); err != nil {
					t.Fatal(err)
				}
			}
			testlink.Directory(t, link, other)
			if err := ws.followFolders(); !errors.Is(err, projects.ErrFolderOwned) || ws.active != nil {
				t.Errorf("the project kept syncing after its link moved into another project: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(other, ".stignore")); !os.IsNotExist(err) {
				t.Error("the background check changed another project's rules", err)
			}
		})
	}
}

func TestOfflineEditDoesNotBlockSessionLookup(t *testing.T) {
	d := testDesktop(t)
	_, unlock := d.lockProject("offline")
	defer unlock()
	if !d.mu.TryLock() {
		t.Fatal("offline editor holds the session map while waiting for the folder lock")
	}
	d.mu.Unlock()
	if d.sessionMu.TryLock() {
		d.sessionMu.Unlock()
		t.Fatal("a new session could race an offline edit")
	}
}

func TestProjectSurvivesEngineExit(t *testing.T) {
	for _, observer := range []string{"monitor", "status"} {
		t.Run(observer, func(t *testing.T) {
			d := testDesktop(t)
			p, err := projects.New("Example", []string{t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			entry := projects.Entry{ID: p.ID, Project: p, Role: "host"}
			if err := d.registry().Save(entry); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			close(done)
			ws := &App{active: &entry, engine: &syncEngine{active: &syncSession{
				done: done,
			}}}
			d.sessions[p.ID] = ws
			if observer == "monitor" {
				d.refreshSession(p.ID, ws)
			}
			for range 2 {
				state, err := d.Status(p.ID)
				if err != nil || state.Entry == nil || state.Entry.ID != p.ID ||
					state.Sync.Running || state.Sync.Error != errSyncExited.Error() {
					t.Fatalf("lost project or exit reason: %+v, %v", state, err)
				}
				d.refreshSession(p.ID, ws)
			}
			list, err := d.Projects()
			if err != nil || list.States[p.ID] != stateError {
				t.Fatalf("expected one stopped project with an issue: %+v, %v", list, err)
			}
			d.StopProject(p.ID)
			state, err := d.Status(p.ID)
			if err != nil || state.Entry == nil || state.Sync.Error != "" {
				t.Fatalf("explicit stop did not clear the issue: %+v, %v", state, err)
			}
		})
	}
}

// The engine can also end between the start of a refresh and its health check.
func TestEngineExitDuringRefreshKeepsItsReason(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	session := &syncSession{
		url: fake.URL, client: fake.Client(), projectID: entry.Project.ID, role: entry.Role, deviceID: testDeviceID("A"),
		manifestDir: d.projectManifestDir(entry), done: make(chan struct{}),
	}
	ws := &App{active: &entry, store: d.registry(), engine: &syncEngine{
		root: d.root, ignoreTemplate: d.ignoreTemplate, active: session, activityIndexes: &d.activityIndexes,
	}}
	d.sessions[entry.ID] = ws
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	end := sync.OnceFunc(func() { close(session.done) })
	ws.engine.deviceName = func() string { // The refresh asks for it before the health check.
		end()
		return "PC"
	}
	d.refreshSession(entry.ID, ws)
	if state, err := d.Status(entry.ID); err != nil || !session.exited() || state.Sync.Running || state.Sync.Error != errSyncExited.Error() {
		t.Fatalf("lost the exit reason: %+v, %v", state, err)
	}
}

// Or while the Manager is asked, who has not decided about this PC yet.
func TestEngineExitDuringJoinKeepsItsReason(t *testing.T) {
	d, done := testDesktop(t), make(chan struct{})
	asked := sync.OnceFunc(func() { close(done) })
	manager := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer manager.Close()
	address := manager.Listener.Addr().(*net.TCPAddr)
	code := connectionCode{Host: address.IP.String(), InvitePort: address.Port, Expires: time.Now().Add(time.Minute).Unix(),
		Fingerprint: fmt.Sprintf("%x", sha256.Sum256(manager.Certificate().Raw))}
	const id = "0123456789abcdef0123456789abcdef"
	ws := &App{store: d.registry(), engine: &syncEngine{active: &syncSession{done: done}},
		waiting: &pendingJoin{code: code, deviceID: testDeviceID("B")}, joining: Join{Name: "Studio"}}
	d.sessions[id] = ws
	d.refreshSession(id, ws)
	if state, err := d.Status(id); err != nil || state.WaitingID != "" || state.Sync.Error != errSyncExited.Error() {
		t.Fatalf("lost the exit reason: %+v, %v", state, err)
	}
	if list, err := d.Projects(); err != nil || len(list.Joins) != 1 || list.Joins[0].Name != "Studio" || list.Joins[0].Reason != errSyncExited.Error() {
		t.Fatalf("the project list does not tell why the request ended: %+v, %v", list.Joins, err)
	}
}

func TestFailedAdmissionReleasesPortOnStatus(t *testing.T) {
	d := testDesktop(t)
	const id = "0123456789abcdef0123456789abcdef"
	ws, err := d.session(id)
	if err != nil {
		t.Fatal(err)
	}
	ws.waiting = &pendingJoin{}
	d.releaseSession(id, ws, true)
	state, err := d.Status(id)
	if err != nil || state.Entry != nil || state.Sync.Error == "" || d.lookup(id) != nil {
		t.Fatalf("failed join remained active or lost its error: %+v, %v", state, err)
	}
	if _, err := os.Stat(filepath.Join(d.library, id+".port")); !os.IsNotExist(err) {
		t.Fatalf("expected released port, got %v", err)
	}
}

func TestProjectStateNamesTheMostUrgentThing(t *testing.T) {
	here, away := []Peer{{Connected: true}, {}}, []Peer{{}}
	idle := []FolderStatus{{State: "idle"}}
	for want, state := range map[string]DesktopState{
		stateStarting: {Sync: SyncStatus{Starting: true}},
		stateStopped:  {},
		stateWaiting:  {WaitingID: "device", Sync: SyncStatus{Running: true}},
		stateAlone:    {Sync: SyncStatus{Running: true, Folders: idle}},
		stateOffline:  {Sync: SyncStatus{Running: true, Peers: away, Folders: idle, Remaining: 3}},
		stateScanning: {Sync: SyncStatus{Running: true, Peers: here, Folders: []FolderStatus{{State: "scanning"}}}},
		// The engine is idle while no connected PC has the missing files.
		stateSyncing: {Sync: SyncStatus{Running: true, Peers: here, Folders: idle, Remaining: 3}},
		stateCurrent: {Sync: SyncStatus{Running: true, Peers: here, Folders: idle}},
		stateError:   {Sync: SyncStatus{Running: true, Peers: here, Folders: []FolderStatus{{State: "missing", Error: "gone"}, {State: "syncing"}}}},
	} {
		if got := state.summary(); got != want {
			t.Errorf("%+v is %q, want %q", state.Sync, got, want)
		}
	}
	if got := (DesktopState{WaitingID: "device", Sync: SyncStatus{Error: "ended"}}).summary(); got != stateError {
		t.Errorf("a failed join is %q", got)
	}
}

func TestAbsentDeviceTellsSinceWhen(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	openFakeSession(t, d, fake, entry)
	away, never, refusing := testDeviceID("B"), testDeviceID("C"), testDeviceID("D")
	last := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	fake.devices = []map[string]any{{"deviceID": away}, {"deviceID": never}, {"deviceID": refusing}}
	fake.seen = map[string]any{
		away: map[string]any{"lastSeen": last, "lastConnectionDurationS": 3600.5}, never: map[string]any{"lastSeen": time.Unix(0, 0)},
		// It ends every connection at once, which the engine counts as seen.
		refusing: map[string]any{"lastSeen": time.Now(), "lastConnectionDurationS": 0.8},
	}
	state, err := d.Status(entry.ID)
	if peers := state.Sync.Peers; err != nil || len(peers) != 3 || peers[0].LastSeen != last.Unix() || peers[1].LastSeen != 0 || peers[2].LastSeen != 0 {
		t.Fatalf("devices = %+v, %v", state.Sync.Peers, err)
	}
	// A project without connected devices syncs all the same.
	if list, err := d.Projects(); err != nil || list.Devices[entry.ID] != (DeviceCount{Connected: 0, Total: 3}) {
		t.Fatalf("projects that sync = %+v, %v", list.Devices, err)
	}
}

// The page names this PC in the last changes also while the sync is stopped.
func TestStoppedProjectKnowsThisDevice(t *testing.T) {
	d := testDesktop(t)
	entry := saveTestProject(t, d, t.TempDir())
	if state, err := d.Status(entry.ID); err != nil || state.Sync.DeviceID != "" {
		t.Fatalf("a project that never ran has the device ID %q: %v", state.Sync.DeviceID, err)
	}
	profile := projectProfilePath(d.root, entry.Role, entry.ID)
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	want := activityTestDevice(t, profile)
	if state, err := d.Status(entry.ID); err != nil || state.State != stateStopped || state.Sync.DeviceID != want {
		t.Fatalf("stopped project = %+v, %v", state, err)
	}
}
