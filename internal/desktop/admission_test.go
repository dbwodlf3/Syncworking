package desktop

import (
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func testManager(t *testing.T) *App {
	t.Helper()
	d := testDesktop(t)
	host, _ := openMember(t, d, saveTestProject(t, d, t.TempDir()), testDeviceID("A"))
	t.Cleanup(host.invite.close)
	return host
}

func createTestCode(t *testing.T, host *App) connectionCode {
	t.Helper()
	result, err := host.CreateCode("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	code, err := parseCode(result.Code)
	if err != nil || code.Expires != result.Expires {
		t.Fatal("inconsistent connection code", err)
	}
	return code
}

// expire moves the deadline of an invitation into the past.
func (a *admissions) expireCode(code connectionCode) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries[tokenDigest(code.Token)].expires = time.Now().Add(-time.Second)
}

func TestApprovedGuestCanJoinAfterTheNextInvitation(t *testing.T) {
	host := testManager(t)
	first, second, stranger := testDeviceID("B"), testDeviceID("C"), testDeviceID("D")
	code := createTestCode(t, host)
	if project, err := code.requestJoin(first, "Studio", 22001); project != nil || err != nil {
		t.Fatal("a request needs approval", err)
	}
	if _, err := host.CreateCode("127.0.0.1"); !errors.Is(err, errInvitationPending) {
		t.Fatal("a new code dropped a request that waits for an answer", err)
	}
	if _, err := host.DecideGuest(first, true); err != nil {
		t.Fatal(err)
	}
	// The Manager invites the next device before the first one asks again, and
	// the first one stays away until its code has expired.
	next := createTestCode(t, host)
	if next.InvitePort != code.InvitePort || next.Token == code.Token {
		t.Fatal("expected one port for all invitations of the project")
	}
	host.invite.expireCode(code)
	host.invite.prune()
	if _, err := code.requestJoin(stranger, "Other", 22001); !errors.Is(err, errAdmissionClosed) {
		t.Fatal("another device used an approved code", err)
	}
	for range 2 { // The first reply can get lost.
		project, err := code.requestJoin(first, "Studio", 22001)
		if err != nil || project == nil || len(project.Folders) != 1 || project.Folders[0].Path != "" {
			t.Fatalf("approved project: %+v, %v", project, err)
		}
		host.invite.prune()
	}
	if project, err := next.requestJoin(second, "Laptop", 22001); project != nil || err != nil {
		t.Fatal("the next invitation is not open", err)
	}
	if _, err := host.DecideGuest(second, false); err != nil {
		t.Fatal(err)
	}
	if _, err := next.requestJoin(second, "Laptop", 22001); !errors.Is(err, errAdmissionClosed) {
		t.Fatal("a refused device can still join", err)
	}
	if _, err := host.DecideGuest(second, true); !errors.Is(err, errRequestEnded) {
		t.Fatal("approved a request that had ended", err)
	}
}

func TestCodeEndsWithItsDeadlineOrTheNextCode(t *testing.T) {
	host := testManager(t)
	replaced, code := createTestCode(t, host), createTestCode(t, host)
	guest := testDeviceID("B")
	if _, err := replaced.requestJoin(guest, "Studio", 22001); !errors.Is(err, errAdmissionClosed) {
		t.Fatal("two codes are valid at once", err)
	}
	// The Manager decides. Its clock and the guest's need not agree.
	code.Expires = time.Now().Add(-time.Hour).Unix()
	if _, err := code.requestJoin(guest, "Studio", 22001); err != nil {
		t.Fatal("the guest's clock ended a valid code", err)
	}
	host.invite.expireCode(code)
	if _, err := code.requestJoin(guest, "Studio", 22001); !errors.Is(err, errAdmissionClosed) {
		t.Fatal("an expired code is still valid", err)
	}
	if state, err := host.Status(); err != nil || state.Pending != nil {
		t.Fatal("an expired request still asks for approval", err)
	}
	host.invite.expireCode(replaced)
	host.invite.prune()
	if host.invite.server != nil {
		t.Fatal("the port stays open without an invitation")
	}
	if _, err := code.requestJoin(guest, "Studio", 22001); !errors.Is(err, errCodeExpired) {
		t.Fatal("expected the likely reason for the Manager's silence", err)
	}
	code.Expires = time.Now().Add(time.Hour).Unix()
	var unreachable unreachableError
	if _, err := code.requestJoin(guest, "Studio", 22001); !errors.As(err, &unreachable) || unreachable.port != code.InvitePort {
		t.Fatal("expected guidance about the connection", err)
	}
	// A Manager that restarted uses another certificate.
	restarted := createTestCode(t, host)
	restarted.Fingerprint = code.Fingerprint
	if _, err := restarted.requestJoin(guest, "Studio", 22001); !errors.Is(err, errAdmissionClosed) {
		t.Fatal("an outdated code keeps the guest waiting", err)
	}
}

func TestStoppedJoinWithdrawsItsRequest(t *testing.T) {
	host := testManager(t)
	code := createTestCode(t, host)
	guest := &App{engine: &syncEngine{active: &syncSession{done: make(chan struct{})}}}
	guest.waiting = &pendingJoin{code: code, deviceID: testDeviceID("B"), name: "Studio"}
	guest.engine.syncPort = 22001
	if _, err := guest.waiting.code.requestJoin(guest.waiting.deviceID, "Studio", 22001); err != nil || host.invite.pending() == nil {
		t.Fatal("the Manager sees no request", err)
	}
	guest.engine.active = nil
	guest.Stop()
	awaitPeerFor(t, 5*time.Second, "the request to disappear", func() bool { return host.invite.pending() == nil })
	// Another device must not take the place of the one that the Manager is
	// comparing, so the code is no longer on offer.
	if _, err := code.requestJoin(testDeviceID("C"), "Studio", 22001); !errors.Is(err, errAdmissionClosed) || host.invite.openCode() != nil {
		t.Fatal("another device used the code of a withdrawn request", err)
	}
	if _, err := code.requestJoin(testDeviceID("B"), "Studio", 22001); err != nil {
		t.Fatal("the device cannot ask again", err)
	}
	code.decline(testDeviceID("C"))
	if request := host.invite.pending(); request == nil || request.DeviceID != testDeviceID("B") {
		t.Fatalf("another device withdrew the request: %+v", request)
	}
}

func TestJoinCanStopWhileTheManagerIsSilent(t *testing.T) {
	silent, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	reached := make(chan net.Conn, 10)
	go func() {
		for {
			conn, err := silent.Accept()
			if err != nil {
				return
			}
			reached <- conn
		}
	}()
	code := connectionCode{Host: "127.0.0.1", InvitePort: silent.Addr().(*net.TCPAddr).Port, Expires: time.Now().Add(time.Hour).Unix()}
	guest := &App{engine: &syncEngine{}, waiting: &pendingJoin{code: code, deviceID: testDeviceID("B")}}
	result := make(chan error, 1)
	go func() {
		_, err := guest.CheckJoin()
		result <- err
	}()
	conn := <-reached
	guest.Stop() // A request to another PC must not hold the project.
	if len(reached) != 0 {
		t.Fatal("stopping waited for the Manager")
	}
	silent.Close()
	conn.Close()
	if err := <-result; err != nil || guest.waiting != nil {
		t.Fatal("a stopped join reported a failure", err)
	}
}

func TestRefusedCodeLeavesTheOpenRequest(t *testing.T) {
	host := testManager(t)
	d := testDesktop(t)
	entry := joinedEntry(t, testDeviceID("C"))
	guest, _ := openMember(t, d, entry, testDeviceID("B"))
	guest.active = nil
	if err := d.registry().Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	code := createTestCode(t, host)
	if _, err := guest.joinInSpace(projects.DefaultSpaceID, code, "", "Team"); err != nil || host.invite.pending() == nil {
		t.Fatal("the Manager sees no request", err)
	}
	refused := code
	refused.Token = strings.Repeat("A", len(code.Token))
	if _, err := guest.joinInSpace(projects.DefaultSpaceID, refused, "", "Other"); !errors.Is(err, errAdmissionClosed) {
		t.Fatal("used a code that the Manager does not know", err)
	}
	if guest.waiting == nil || guest.waiting.code != code || guest.joining.Name != "Team" || guest.engine.liveDevice() == "" {
		t.Fatalf("the open request was dropped: %+v", guest.waiting)
	}
	if _, err := host.DecideGuest(testDeviceID("B"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := guest.CheckJoin(); !errors.Is(err, errAdmissionClosed) || guest.waiting != nil || guest.engine.active != nil {
		t.Fatalf("the engine outlived the refused request: %v", err)
	}
}

// The start and the first scan can delay the next reply of the engine. The
// Manager keeps the request, and the project that this PC has joined stays open.
func TestSlowEngineKeepsTheJoinedProject(t *testing.T) {
	for _, approvedBefore := range []bool{false, true} {
		host := testManager(t)
		d := testDesktop(t)
		self, code := testDeviceID("B"), createTestCode(t, host)
		code.VerifyGuest = true
		project := host.active.Project.ForSharing()
		entry := projects.Entry{ID: guestEntryID(code), Project: project, Role: "guest", HostID: code.DeviceID}
		entry.Project.Folders[0].Path = t.TempDir()
		guest, engine := openMember(t, d, entry, self)
		guest.active, engine.config["folders"] = nil, []any{}
		if err := d.registry().Remove(entry.ID); err != nil {
			t.Fatal(err)
		}
		engine.stall("system/connections")
		var remembered string
		guest.onProjectJoined = func(id, _ string) { remembered = id }
		join := guest.CheckJoin
		if approvedBefore {
			// The app restarted before it noticed the approval.
			if _, err := code.requestJoin(self, "Studio", 22001); err != nil {
				t.Fatal(err)
			}
			join = func() (DesktopState, error) {
				return guest.joinInSpace(projects.DefaultSpaceID, code, "", "Team")
			}
		} else if state, err := guest.joinInSpace(projects.DefaultSpaceID, code, "", "Team"); err != nil || guest.waiting == nil ||
			state.State != stateWaiting || state.WaitingID != self || state.ApprovalCode != guestApprovalCode(code.Token, self) {
			t.Fatalf("the request: %+v, %v", state, err)
		}
		if _, err := host.DecideGuest(self, true); err != nil {
			t.Fatal(err)
		}
		state, err := join()
		if err != nil || state.Entry == nil || state.Entry.ID != entry.ID || !state.Sync.Running || remembered != entry.ID {
			t.Fatalf("approved before %t: joined %q, %+v, %v", approvedBefore, remembered, state, err)
		}
		guest.mu.Lock() // The next reading of its state waits for the engine.
		listed := guest.summary()
		guest.mu.Unlock()
		if guest.active == nil || guest.waiting != nil || guest.engine.liveDevice() != self || !listed.running || listed.state != stateStarting {
			t.Fatalf("approved before %t: the project does not run: %+v, %+v", approvedBefore, guest.waiting, listed)
		}
	}
}

// The engine can also be too busy to describe the project after a change. The
// change counts nevertheless, so nobody hears of a failure.
func TestSlowEngineKeepsAFinishedChange(t *testing.T) {
	d := testDesktop(t)
	self, managerID, other := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	ws, engine := openMember(t, d, entry, self, managerID)
	t.Cleanup(ws.invite.close)
	added := t.TempDir()
	for _, change := range []struct {
		name    string
		answers int // Before the change.
		make    func() (DesktopState, error)
		made    func() bool
	}{
		{"open", 0, func() (DesktopState, error) { return d.OpenProject(entry.ID, "") }, func() bool { return true }},
		{"take over", 1, func() (DesktopState, error) { return d.TakeOverProject(entry.ID) }, func() bool { return ws.active.Manages }},
		{"approve", 0, func() (DesktopState, error) { return ws.DecideGuest(other, true) }, func() bool { return slices.Contains(engine.devices(), other) }},
		{"revoke", 0, func() (DesktopState, error) { return ws.RevokeGuest(other) }, func() bool { return !slices.Contains(engine.devices(), other) }},
		{"add a folder", 0, func() (DesktopState, error) { return d.ChangeFolder(entry.ID, added, "") }, func() bool { return len(ws.active.Project.Folders) == 2 }},
	} {
		if change.name == "approve" {
			if _, err := createTestCode(t, ws).requestJoin(other, "Studio", 22001); err != nil {
				t.Fatal(err)
			}
		}
		engine.stallAfter(change.answers, "system/connections")
		state, err := change.make()
		if err != nil || !change.made() || state.State != stateUnknown || state.Entry == nil || state.Entry.ID != entry.ID || !state.Sync.Running || state.Sync.DeviceID != self {
			t.Errorf("%s: %+v, %v", change.name, state, err)
		}
		if !agentProjectDetail(entry.ID, state).Sync.Starting {
			t.Errorf("%s: an agent takes the numbers for the result", change.name)
		}
		engine.stall("")
	}
}

// A project that is already on this PC stays open, whatever the Manager says.
func TestReconnectingProjectKeepsRunning(t *testing.T) {
	host := testManager(t)
	d := testDesktop(t)
	self, managerID := testDeviceID("B"), testDeviceID("C")
	project := host.engine.active.project.ForSharing()
	project.Folders[0].Path = t.TempDir()
	entry := projects.Entry{ID: guestEntryID(connectionCode{ProjectID: project.ID, DeviceID: managerID}), Project: project, Role: "guest", HostID: managerID}
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	entry, err := d.registry().Read(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	guest, _ := openMember(t, d, entry, self, managerID)
	check := func(waitingID, joinError, listed string) {
		t.Helper()
		state, err := d.Status(entry.ID)
		if err != nil || state.Entry == nil || !state.Sync.Running || state.Sync.Error != "" || state.WaitingID != waitingID || state.JoinError != joinError {
			t.Fatalf("unexpected state: %+v, %v", state, err)
		}
		list, err := d.Projects()
		if err != nil || list.States[entry.ID] != listed || len(list.Joins) != 0 {
			t.Fatalf("listed as %q, want %q: %+v, %v", list.States[entry.ID], listed, list, err)
		}
		if got := slices.Contains(d.interruptions(), "admission"); got != (waitingID != "") {
			t.Fatalf("a restart would drop a request: %t", got)
		}
	}
	reconnect := func(code connectionCode) {
		t.Helper()
		if id, err := d.ReconnectProject(code.String(), ""); err != nil || id != entry.ID {
			t.Fatal(id, err)
		}
		check(self, "", stateOffline)
	}
	code := createTestCode(t, host)
	if _, err := d.JoinInSpace(projects.DefaultSpaceID, code.String(), ""); !errors.Is(err, errProjectOnThisPC) {
		t.Fatal("shared the files of this PC without asking a person", err)
	}
	reconnect(code)
	d.CancelReconnect(entry.ID)
	check("", "", stateOffline)
	awaitPeerFor(t, 5*time.Second, "the request to disappear", func() bool { return host.invite.pending() == nil })

	reconnect(code)
	reconnect(code) // Accepting it twice does not withdraw the request.
	if _, err := host.DecideGuest(self, false); err != nil {
		t.Fatal(err)
	}
	for range 2 { // The reason stays until a person has seen it.
		d.refreshSession(entry.ID, guest)
		check("", errAdmissionClosed.Error(), stateError)
	}
	if _, err := d.ReconnectProject(code.String(), ""); !errors.Is(err, errAdmissionClosed) {
		t.Fatal("reused a refused code", err)
	}
	check("", "", stateOffline)

	reconnect(createTestCode(t, host))
	if _, err := host.DecideGuest(self, true); err != nil {
		t.Fatal(err)
	}
	d.refreshSession(entry.ID, guest)
	check("", "", stateOffline)
	if got := guest.active; got.HostID != testDeviceID("A") || got.Project.Folders[0].Path != entry.Project.Folders[0].Path {
		t.Fatalf("after the approval: %+v", got)
	}
}
