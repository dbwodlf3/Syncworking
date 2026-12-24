package desktop

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestEveryRequestIsListedAndCallsOnce(t *testing.T) {
	d := testDesktop(t)
	d.nearby = testDiscovery(t)
	inbox := openTestInbox(t, d.nearby)
	ws := &App{active: &projects.Entry{ID: "project"}, engine: &syncEngine{}}
	d.sessions["project"] = ws
	calls := 0
	d.callAttention = func() { calls++ }
	var last notices
	check := func(step string, wantCalls int, want ...Request) {
		t.Helper()
		for range 2 { // The second look finds nothing new.
			last = d.notice(last)
		}
		list, err := d.Projects()
		if err != nil || !slices.Equal(list.Requests, want) || calls != wantCalls {
			t.Fatalf("%s: requests %+v after %d calls, %v", step, list.Requests, calls, err)
		}
	}
	later := func() {
		for id, stop := range last.halted {
			for _, at := range []*time.Time{&stop.call, &stop.over} {
				if !at.IsZero() {
					*at = at.Add(-time.Minute)
				}
			}
			last.halted[id] = stop
		}
	}
	join := Request{Kind: requestJoin, ProjectID: "project", DeviceID: "GUEST", Name: "New PC"}
	signIn := Request{requestSSH, "project", "MEMBER", "Studio", "first"}
	check("nothing to answer", 0)
	ws.invite.current = &invitation{request: &AdmissionRequest{DeviceID: "GUEST", Name: "New PC"}, expires: time.Now().Add(time.Hour)}
	check("request to join", 1, join)
	ask := func(id string) {
		ws.signIns = signInRequests("project", []Peer{{ID: "MEMBER", Name: "studio-pc", DisplayName: "Studio", SSHRequest: true, signIn: id}, {ID: "OTHER"}})
	}
	ask("first")
	check("request to sign in", 2, join, signIn)
	ws.signIns = nil
	check("the PC that asks is away", 2, join)
	ask("first")
	check("it is back with the same request", 2, join, signIn)
	signIn.id = "second"
	ask("second")
	check("it asks again", 3, join, signIn)
	guest := ws.invite.current
	ws.invite.current = nil
	check("answered request", 3, signIn)
	ws.invite.current = guest
	check("the same PC asks to join again", 4, join, signIn)
	guest.expires = time.Now().Add(-time.Minute)
	check("expired request", 4, signIn)
	inbox.add(DirectInvitation{ID: "offer", Expires: time.Now().Add(time.Minute).Unix()})
	check("received invitation", 5, signIn)
	inbox.markWithdrawn("offer")
	check("withdrawn invitation", 5, signIn)

	// Sync that stops by itself is as urgent, and nobody sees it in the tray.
	folder := func(state, problem string) DesktopState {
		return DesktopState{State: stateError, Sync: SyncStatus{Running: true, Folders: []FolderStatus{{State: state, Error: problem}}}}
	}
	show := func(state DesktopState) { ws.summarized = sessionSummary{state: state.State, halted: state.halted()} }
	missing, running := folder("missing", "gone"), DesktopState{State: stateCurrent, Sync: SyncStatus{Running: true}}
	show(folder("idle", "open in another program"))
	check("a file that is open here", 5, signIn)
	show(missing)
	check("missing folder", 6, signIn)
	later()
	check("a problem that stays", 6, signIn)
	for range 2 {
		show(running)
		check("folder is back", 6, signIn)
		show(missing)
		check("the same problem again within a minute", 6, signIn)
	}
	later()
	check("it has stayed for a minute this time", 7, signIn)
	show(running)
	check("folder is back for good", 7, signIn)
	later()
	check("sync has run for a minute", 7, signIn)
	show(missing)
	check("a new problem", 8, signIn)
	for _, staged := range []string{"project-1.tmp", "project-2.tmp"} {
		d.setSessionFailure("project", ws, &os.PathError{Op: "write", Path: staged, Err: errors.New("the disk is full")})
		check("the project cannot be saved in "+staged, 9, signIn)
	}
	d.restoreFailed.Store(true)
	check("projects that did not start again", 10, signIn)
	asking := &App{waiting: &pendingJoin{}, engine: &syncEngine{}}
	d.sessions["asking"] = asking
	for _, silence := range []error{unreachableError{1, errors.New("the Manager is away")}, context.DeadlineExceeded, errCodeExpired} {
		d.setSessionFailure("asking", asking, silence)
		check("a request that is sent again by itself", 10, signIn)
	}
	d.setSessionFailure("asking", asking, errors.New("no place for the folders"))
	check("an approved request that fails here", 11, signIn)
	d.setSessionFailure("project", ws, errSyncExited)
	ws.active = nil
	check("engine that ended", 12)
}

// What the engine cannot say for a moment has neither ended nor begun again.
func TestUnreadableStateKeepsItsCall(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	ws := openFakeSession(t, d, fake, entry)
	if err := ws.engine.configure(entry.Project); err != nil {
		t.Fatal(err)
	}
	fake.status[entry.Project.Folders[0].ID] = map[string]any{"state": "error", "error": "folder path missing"}
	if _, err := d.Status(entry.ID); err != nil || ws.summarized.halted == "" {
		t.Fatalf("a missing folder does not call: %+v, %v", ws.summarized, err)
	}
	fake.mu.Lock()
	fake.broken = true
	fake.mu.Unlock()
	if _, err := d.Status(entry.ID); err == nil || ws.summarized.state != stateUnknown || ws.summarized.halted == "" {
		t.Fatalf("an unreadable state ends the call: %+v, %v", ws.summarized, err)
	}
}

// A project that starts again has no reason to show any more.
func TestStartingProjectShowsNoOldReason(t *testing.T) {
	d := testDesktop(t)
	entry := saveTestProject(t, d, t.TempDir())
	d.failures[entry.ID] = sessionFailure{message: errSyncExited.Error()}
	if list, err := d.Projects(); err != nil || list.States[entry.ID] != stateError || list.Reasons[entry.ID] == "" {
		t.Fatalf("failed project: %+v, %v", list, err)
	}
	defer d.markStarting(entry.ID)()
	if list, err := d.Projects(); err != nil || list.States[entry.ID] != stateStarting || list.Reasons[entry.ID] != "" {
		t.Fatalf("starting project: %+v, %v", list, err)
	}
}
