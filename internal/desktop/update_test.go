package desktop

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

func TestAutomaticUpdateForApprovedGuest(t *testing.T) {
	d := &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}
	entry := registerAgentProject(t, d, "Local fixture")
	const target = "v1.2.3"
	if _, err := d.saveUpdateProjects(target, true); !errors.Is(err, errUpdatePostponed) {
		t.Fatal("host-only PC was scheduled", err)
	}
	entry.Role = "guest"
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	if err := d.postponeUpdate(target, 6*time.Hour); err != nil {
		t.Fatal(err)
	}
	again := &Desktop{library: d.library, lastProjectPath: d.lastProjectPath}
	if due, err := again.automaticUpdateDue(target); due || err != nil {
		t.Fatal("lost the deferral on restart", err)
	}
	if due, err := again.automaticUpdateDue("v1.2.4"); !due || err != nil {
		t.Fatal("deferred a different release", err)
	}
	if err := again.postponeUpdate(target, -time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := again.saveUpdateProjects(target, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.saveUpdateProjects(target, true); !errors.Is(err, errUpdatePostponed) {
		t.Fatal("scheduled the same restart twice", err)
	}
}

func TestUpdateRollbackRestoresInTheNextProcess(t *testing.T) {
	d := &Desktop{library: t.TempDir(), releaseVersion: "v1.0.6+preview", lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}
	// Another program may have been given the number of the earlier process.
	for _, tc := range []struct {
		pid      int
		consumed bool
	}{{os.Getpid(), false}, {os.Getppid(), true}} {
		record := updateProjects{Version: "v1.2.3", PreviousVersion: d.releaseVersion, PreviousPID: tc.pid}
		if err := atomicfile.WriteJSON(d.updateProjectsPath(), record); err != nil {
			t.Fatal(err)
		}
		if _, err := d.RestoreStartupProjects(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(d.updateProjectsPath()); os.IsNotExist(err) != tc.consumed {
			t.Fatalf("restart handoff of process %d: %v", tc.pid, err)
		}
	}
}

func TestFailedUpdateIsRetriedLessAndLess(t *testing.T) {
	d := &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}
	entry := registerAgentProject(t, d, "Blocked update")
	entry.Role = "guest"
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	due := func(version string) bool {
		t.Helper()
		due, err := d.automaticUpdateDue(version)
		if err != nil {
			t.Fatal(err)
		}
		return due
	}
	pass := func(duration time.Duration) {
		t.Helper()
		later, err := d.readPostponedUpdate("v1.2.3")
		if err != nil {
			t.Fatal(err)
		}
		later.Until = later.Until.Add(-duration)
		if err := atomicfile.WriteJSON(d.postponedUpdatePath(), later); err != nil {
			t.Fatal(err)
		}
	}
	for _, wait := range []time.Duration{30 * time.Minute, 6 * time.Hour, 24 * time.Hour} {
		if !due("v1.2.3") {
			t.Fatal("no attempt before waiting", wait)
		}
		if _, err := d.saveUpdateProjects("v1.2.3", true); err != nil {
			t.Fatal(err)
		}
		pass(wait - time.Minute)
		if due("v1.2.3") {
			t.Fatal("next attempt came before", wait)
		}
		pass(time.Minute)
	}
	// Postponing an attempt does not forget the earlier ones.
	if err := d.postponeUpdate("v1.2.3", time.Hour); err != nil {
		t.Fatal(err)
	}
	pass(time.Hour)
	if _, err := d.saveUpdateProjects("v1.2.3", true); err != nil {
		t.Fatal(err)
	}
	pass(365 * 24 * time.Hour)
	if due("v1.2.3") || !due("v1.2.4") {
		t.Fatal("did not stop after the last attempt, or stopped for a newer release too")
	}
	if _, err := d.saveUpdateProjects("v1.2.3", false); err != nil {
		t.Fatal("a person can still try", err)
	}
}

func TestDamagedUpdateNotesDoNotBlockUpdates(t *testing.T) {
	d := &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json"), releaseVersion: "v1.2.2"}
	entry := registerAgentProject(t, d, "Power cut")
	entry.Role = "guest"
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	damage := func() {
		for _, path := range []string{d.updateProjectsPath(), d.postponedUpdatePath()} {
			if err := os.WriteFile(path, make([]byte, 64), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	damage()
	if _, err := d.RestoreStartupProjects(); err != nil {
		t.Fatal("cannot start", err)
	}
	damage()
	if due, err := d.automaticUpdateDue("v1.2.3"); !due || err != nil {
		t.Fatal("automatic updates stopped", err)
	}
	damage()
	if _, err := d.saveUpdateProjects("v1.2.3", false); err != nil {
		t.Fatal("cannot restart", err)
	}
}

func TestUpdateRetryCounterStaysInRange(t *testing.T) {
	d := &Desktop{lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}
	const version = "v1.2.3"
	for _, tc := range []struct{ before, after int }{{math.MaxInt, len(updateRetryDelays) + 1}, {-1, 1}} {
		if err := atomicfile.WriteJSON(d.postponedUpdatePath(), postponedUpdate{Version: version, Attempts: tc.before}); err != nil {
			t.Fatal(err)
		}
		if err := d.recordUpdateAttempt(version); err != nil {
			t.Fatal(err)
		}
		got, err := d.readPostponedUpdate(version)
		if err != nil || got.Attempts != tc.after || !got.waiting() {
			t.Errorf("after %d attempts: %+v, %v", tc.before, got, err)
		}
	}
}

func TestFailedUpdatePreservesUnrestoredProjects(t *testing.T) {
	d := &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json"), releaseVersion: "v1.2.2"}
	entry := registerAgentProject(t, d, "Offline volume")
	previous := updateProjects{Version: d.releaseVersion, Projects: []lastProject{{ID: entry.ID, Binary: "offline-engine"}}}
	if err := atomicfile.WriteJSON(d.updateProjectsPath(), previous); err != nil {
		t.Fatal(err)
	}
	undo, err := d.saveUpdateProjects("v1.2.3", false)
	if err != nil {
		t.Fatal(err)
	}
	next, err := d.readUpdateProjects()
	if err != nil || !reflect.DeepEqual(next.Projects, previous.Projects) {
		t.Fatal("lost the offline project during a later update", err)
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	before, err := d.readUpdateProjects()
	if err != nil || !reflect.DeepEqual(before, previous) {
		t.Fatal("failed helper startup discarded pending restoration", err)
	}
}

func TestUpdateRepeatsAnUnreadMessage(t *testing.T) {
	d := testDesktop(t)
	d.lastProjectPath, d.releaseVersion = filepath.Join(t.TempDir(), "last-project.json"), "v1.2.3"
	entry := joinedEntry(t, testDeviceID("B"))
	ws, _ := openMember(t, d, entry, testDeviceID("A"), testDeviceID("B"))
	for _, tc := range []struct {
		request *pendingReconnect
		want    string
	}{{nil, errDeletionsSent.Error()}, {&pendingReconnect{}, ""}} {
		ws.reconnect, ws.joinError = tc.request, errDeletionsSent.Error()
		if _, err := d.saveUpdateProjects(d.releaseVersion, false); err != nil {
			t.Fatal(err)
		}
		ws.reconnect, ws.joinError = nil, "" // The next process knows neither.
		if _, err := d.RestoreStartupProjects(); err != nil {
			t.Fatal(err)
		}
		if state, err := d.Status(entry.ID); err != nil || state.JoinError != tc.want {
			t.Fatalf("after the restart: %q, %v, want %q", state.JoinError, err, tc.want)
		}
	}
}

func TestUpdateRestoresOnlyOpenProjects(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	base := t.TempDir()
	library := filepath.Join(base, "projects")
	if err := os.Mkdir(library, 0700); err != nil {
		t.Fatal(err)
	}
	makeDesktop := func(version string) *Desktop {
		d := &Desktop{library: library, root: filepath.Join(base, "profiles"), lastProjectPath: filepath.Join(base, "last-project.json"),
			releaseVersion: version, ignoreTemplate: testIgnoreTemplate(t), sessions: map[string]*App{}, failures: map[string]sessionFailure{}, done: make(chan struct{})}
		t.Cleanup(d.shutdown)
		return d
	}
	old := makeDesktop("v1.0.1")
	stopped, err := createTestProject(old, "Stopped", []string{t.TempDir()}, binary)
	if err != nil {
		t.Fatal(err)
	}
	old.StopProject(stopped.Entry.ID)
	var active []DesktopState
	for _, name := range []string{"First", "Second"} {
		state, err := createTestProject(old, name, []string{t.TempDir()}, binary)
		if err != nil {
			t.Fatal(err)
		}
		active = append(active, state)
	}
	if _, err := old.saveUpdateProjects("v1.2.3", false); err != nil {
		t.Fatal(err)
	}
	if state, err := old.RestoreStartupProjects(); err != nil || state.Entry != nil {
		t.Fatal("old build consumed update handoff", err)
	}
	for _, ws := range old.snapshot() {
		ws.Stop()
	}
	next := makeDesktop("v1.2.3")
	selected, err := next.RestoreStartupProjects()
	if err != nil || selected.Entry == nil || selected.Entry.ID != active[1].Entry.ID {
		t.Fatal("last active project was not selected", err)
	}
	for _, prior := range active {
		state, err := next.Status(prior.Entry.ID)
		if err != nil || !state.Sync.Running || state.Sync.DeviceID != prior.Sync.DeviceID {
			t.Fatal("did not restore original device", err)
		}
	}
	if next.lookup(stopped.Entry.ID) != nil {
		t.Fatal("restored stopped project")
	}
	if state, err := next.RestoreStartupProjects(); err != nil || state.Entry != nil {
		t.Fatal("update handoff was consumed twice", err)
	}
}
