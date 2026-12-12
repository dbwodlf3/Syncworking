package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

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
				done: done, exitError: errors.New("fixture exited"),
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
			if err != nil || len(list.Open) != 0 || !slices.Equal(list.Issues, []string{p.ID}) {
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

func TestProjectListShowsLiveApprovals(t *testing.T) {
	d := testDesktop(t)
	ws := &App{active: &projects.Entry{}, engine: &syncEngine{}}
	d.sessions["example"] = ws
	ws.invite = &invitation{request: &AdmissionRequest{}, expires: time.Now().Add(time.Hour)}
	defer func() { ws.invite = nil }()
	list, err := d.Projects()
	if err != nil || !slices.Equal(list.Approvals, []string{"example"}) {
		t.Fatalf("pending approval missing: %+v, %v", list, err)
	}
	ws.invite.expires = time.Now().Add(-time.Minute)
	list, err = d.Projects()
	if err != nil || len(list.Approvals) != 0 {
		t.Fatalf("expired approval still shown: %+v, %v", list, err)
	}
}
