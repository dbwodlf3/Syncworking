package desktop

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestLastProjectsFollowWhatIsOpen(t *testing.T) {
	d := &Desktop{lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}
	want := func(ids ...string) {
		t.Helper()
		var got []string
		projects, err := d.readLastProjects()
		for _, project := range projects {
			got = append(got, project.ID)
		}
		if err != nil || !slices.Equal(got, ids) {
			t.Fatalf("projects that sync: %v, %v, want %v", got, err, ids)
		}
	}
	want()
	// Earlier versions kept one project, and still find the last one.
	if err := os.WriteFile(d.lastProjectPath, []byte(`{"ID":"a","Binary":"engine"}`), 0600); err != nil {
		t.Fatal(err)
	}
	want("a")
	d.rememberLastProject("b", "")
	d.rememberLastProject("c", " other engine ")
	want("a", "b", "c")
	data, err := os.ReadFile(d.lastProjectPath)
	var earlier struct{ ID, Binary string }
	if err := errors.Join(err, json.Unmarshal(data, &earlier)); err != nil || earlier.ID != "c" || earlier.Binary != "other engine" {
		t.Fatalf("an earlier version reads %+v, %v", earlier, err)
	}
	d.rememberLastProject("a", "engine")
	want("b", "c", "a")
	d.forgetLastProject("a")
	d.forgetLastProject("b")
	want("c")
	d.forgetLastProject("c")
	d.forgetLastProject("c")
	want()
	if err := os.WriteFile(d.lastProjectPath, make([]byte, 64), 0600); err != nil {
		t.Fatal(err)
	}
	d.rememberLastProject("b", "") // After a power cut.
	want("b")
}

func TestLoginGoesOnWithWhatRanBefore(t *testing.T) {
	d := testDesktop(t)
	d.lastProjectPath, d.releaseVersion = filepath.Join(t.TempDir(), "last-project.json"), "v1.2.3"
	entry := joinedEntry(t, testDeviceID("B"))
	openMember(t, d, entry, testDeviceID("A"), testDeviceID("B"))
	absent, stopped := registerAgentProject(t, d, "Engine is absent"), registerAgentProject(t, d, "Stopped")
	for _, id := range []string{stopped.ID, absent.ID, entry.ID} {
		d.rememberLastProject(id, "absent engine")
	}
	d.StopProject(stopped.ID)
	restore := func(selected string, waiting ...string) {
		t.Helper()
		state, err := d.RestoreStartupProjects()
		if (err != nil) != (len(waiting) > 0) || d.restoreFailed.Load() != (err != nil) {
			t.Fatalf("waiting for %v: %v", waiting, err)
		}
		if opened := state.Entry != nil; opened != (selected != "") || opened && state.Entry.ID != selected {
			t.Fatalf("selected %+v, want %q", state.Entry, selected)
		}
		var left []string
		note, err := d.readUpdateProjects()
		for _, project := range note.Projects {
			left = append(left, project.ID)
		}
		if !slices.Equal(left, waiting) || (err == nil) != (len(waiting) > 0) {
			t.Fatalf("still to open: %v, %v, want %v", left, err, waiting)
		}
	}
	restore("") // Somebody who opens the app decides about the projects.
	d.loginLaunch.Store(true)
	restore(entry.ID, absent.ID)
	restore("", absent.ID) // The next try has only this one left.
	d.StopProject(absent.ID)
	restore("")
	if last, err := d.readLastProjects(); err != nil || !reflect.DeepEqual(last, []lastProject{{ID: entry.ID, Binary: "absent engine"}}) {
		t.Fatalf("the next login opens %+v, %v", last, err)
	}
}

func TestLoginOpensProjectsAgain(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	base := t.TempDir()
	library := filepath.Join(base, "projects")
	if err := os.Mkdir(library, 0700); err != nil {
		t.Fatal(err)
	}
	start := func(login bool) *Desktop {
		d := &Desktop{
			ignoreTemplate: testIgnoreTemplate(t),
			root:           filepath.Join(base, "profiles"), library: library,
			sessions: make(map[string]*App), failures: make(map[string]sessionFailure), done: make(chan struct{}),
			lastProjectPath: filepath.Join(base, "last-project.json"),
		}
		d.loginLaunch.Store(login)
		return d
	}
	previous := start(false)
	created := make(map[string]DesktopState)
	for _, name := range []string{"First", "Stopped", "Last"} {
		state, err := createTestProject(previous, name, []string{t.TempDir()}, binary)
		if err != nil {
			previous.shutdown()
			t.Fatal(err)
		}
		created[name] = state
	}
	previous.StopProject(created["Stopped"].Entry.ID)
	previous.shutdown() // Quitting the app does not mean that somebody stopped the others.

	manual := start(false)
	defer manual.shutdown()
	if state, err := manual.RestoreStartupProjects(); err != nil || state.Entry != nil {
		t.Fatalf("a person's launch opened a project: %+v, %v", state, err)
	}
	login := start(true)
	defer login.shutdown()
	selected, err := login.RestoreStartupProjects()
	if err != nil || selected.Entry == nil || selected.Entry.ID != created["Last"].Entry.ID {
		t.Fatalf("selected after login: %+v, %v", selected, err)
	}
	for _, name := range []string{"First", "Last"} {
		state, err := login.Status(created[name].Entry.ID)
		if err != nil || !state.Sync.Running || state.Sync.DeviceID != created[name].Sync.DeviceID {
			t.Fatalf("%s does not sync with its own profile: %+v, %v", name, state, err)
		}
	}
	if list, err := login.Projects(); err != nil || len(list.States) != 2 {
		t.Fatalf("open projects after login: %+v, %v", list.States, err)
	}
}
