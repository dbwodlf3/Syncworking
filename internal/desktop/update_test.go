package desktop

import (
	"errors"
	"os"
	"os/exec"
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
	d.sessions = map[string]*App{"pending": {waiting: &pendingJoin{}}}
	if _, err := d.saveUpdateProjects(target, true); !errors.Is(err, errUpdateAdmission) {
		t.Fatal("interrupted an admission", err)
	}
	delete(d.sessions, "pending")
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

func TestUpdateRollbackRestoresAfterPreviousProcessExits(t *testing.T) {
	d := &Desktop{library: t.TempDir(), releaseVersion: "v1.0.6+preview", lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exited := exec.Command(exe, "-test.run=^$")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	record := updateProjects{Version: "v1.2.3", PreviousVersion: d.releaseVersion, PreviousPID: exited.Process.Pid}
	if err := atomicfile.WriteJSON(d.updateProjectsPath(), record); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RestoreStartupProjects(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.updateProjectsPath()); !os.IsNotExist(err) {
		t.Fatal("rollback left the restart handoff behind", err)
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
			releaseVersion: version, ignoreTemplate: testIgnoreTemplate(t), sessions: map[string]*App{}, failures: map[string]string{}, done: make(chan struct{})}
		t.Cleanup(d.shutdown)
		return d
	}
	old := makeDesktop("v1.0.1")
	stopped, err := old.CreateProject("Stopped", []string{t.TempDir()}, binary)
	if err != nil {
		t.Fatal(err)
	}
	old.StopProject(stopped.Entry.ID)
	var active []DesktopState
	for _, name := range []string{"First", "Second"} {
		state, err := old.CreateProject(name, []string{t.TempDir()}, binary)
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
