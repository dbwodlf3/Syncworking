package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreLastProjectOnLogin(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	base := t.TempDir()
	library := filepath.Join(base, "projects")
	if err := os.Mkdir(library, 0700); err != nil {
		t.Fatal(err)
	}
	newDesktop := func(login bool) *Desktop {
		return &Desktop{
			ignoreTemplate: testIgnoreTemplate(t),
			root:           filepath.Join(base, "profiles"), library: library,
			sessions: make(map[string]*App), failures: make(map[string]sessionFailure), done: make(chan struct{}),
			lastProjectPath: filepath.Join(base, "last-project.json"), loginLaunch: login,
		}
	}
	previous := newDesktop(false)
	t.Cleanup(previous.shutdown)
	if _, err := createTestProject(previous, "Earlier project", []string{t.TempDir()}, binary); err != nil {
		t.Fatal(err)
	}
	last, err := createTestProject(previous, "Last project", []string{t.TempDir()}, binary)
	if err != nil {
		t.Fatal(err)
	}
	remembered, err := previous.readLastProject()
	if err != nil || remembered.ID != last.Entry.ID || remembered.Binary != binary {
		t.Fatalf("saved project = %+v, %v", remembered, err)
	}
	for _, app := range previous.snapshot() {
		app.Stop() // The app's shutdown stops engines without clearing the user's selection.
	}

	manual := newDesktop(false)
	if state, err := manual.RestoreLoginProject(); err != nil || state.Entry != nil {
		t.Fatalf("manual launch restored a project: %+v, %v", state, err)
	}
	login := newDesktop(true)
	t.Cleanup(login.shutdown)
	state, err := login.RestoreLoginProject()
	if err != nil || state.Entry == nil || state.Entry.ID != last.Entry.ID || !state.Sync.Running || state.Sync.DeviceID != last.Sync.DeviceID {
		t.Fatalf("login did not resume the last project with its existing profile: %+v, %v", state, err)
	}
	if list, err := login.Projects(); err != nil || len(list.States) != 1 || list.States[last.Entry.ID] == "" {
		t.Fatalf("unexpected open projects after login: %+v, %v", list, err)
	}
	if state, err := login.RestoreLoginProject(); err != nil || state.Entry != nil {
		t.Fatalf("login restored more than once: %+v, %v", state, err)
	}
	login.StopProject(last.Entry.ID)
	afterStop := newDesktop(true)
	t.Cleanup(afterStop.shutdown)
	if state, err := afterStop.RestoreLoginProject(); err != nil || state.Entry != nil {
		t.Fatalf("explicitly stopped project was restored: %+v, %v", state, err)
	}
}
