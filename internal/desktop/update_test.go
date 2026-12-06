package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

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
	if err := old.saveUpdateProjects("v1.2.3"); err != nil {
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
