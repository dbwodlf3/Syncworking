package desktop

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func testIgnoreTemplate(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "stignore.template"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func testApp(t *testing.T, name string, ports [2]int) *App {
	t.Helper()
	root := t.TempDir()
	library := filepath.Join(root, name, "projects")
	if err := os.MkdirAll(library, 0700); err != nil {
		t.Fatal(err)
	}
	app := &App{
		store:  projects.Store{Directory: library, FolderRoot: filepath.Join(root, "received")},
		engine: &syncEngine{ignoreTemplate: testIgnoreTemplate(t), root: filepath.Join(root, name, "profiles"), guiPort: ports[0], syncPort: ports[1]},
	}
	t.Cleanup(app.Stop)
	return app
}

func TestJoinRechecksParsedCodeExpiry(t *testing.T) {
	app := &App{}
	code := connectionCode{Expires: time.Now().Add(-time.Second).Unix()}
	if _, err := app.joinInSpace(projects.DefaultSpaceID, code, ""); !errors.Is(err, errCodeExpired) {
		t.Fatalf("expired invitation reached project setup: %v", err)
	}
}

func TestProjectAdmissionAndRevocation(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING to a Syncthing 2.x executable")
	}
	var listeners [4]net.Listener
	var ports [4]int
	for i := range listeners {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[i] = listener
		ports[i] = listener.Addr().(*net.TCPAddr).Port
		t.Cleanup(func() { _ = listener.Close() })
	}
	for _, listener := range listeners {
		_ = listener.Close()
	}

	host := testApp(t, "host", [2]int{ports[0], ports[1]})
	guest := testApp(t, "guest", [2]int{ports[2], ports[3]})
	roots := []string{t.TempDir(), t.TempDir()}
	folders := []string{filepath.Join(roots[0], "source & scripts"), filepath.Join(roots[1], "media files")}
	for _, folder := range folders {
		if err := os.Mkdir(folder, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "baseline.txt"), []byte("already here"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	hostState, err := host.CreateProject("BlueBird", folders, binary)
	if err != nil {
		t.Fatal(err)
	}
	if len(hostState.Entry.Project.Folders) != 2 {
		t.Fatal("project did not register both directories")
	}
	setupInvite := func() InvitationResult {
		t.Helper()
		host.invite.close()
		active, result, err := host.engine.invite("127.0.0.1", 0)
		if err != nil {
			t.Fatal(err)
		}
		host.invite = active
		return result
	}
	first := setupInvite()
	waiting, err := guest.Join(first.Code, binary)
	if err != nil || waiting.WaitingID == "" {
		t.Fatalf("expected pending admission: %v", err)
	}
	before, err := host.Status()
	if err != nil || before.Pending == nil || len(before.Sync.Peers) != 0 {
		t.Fatalf("unapproved guest was added: %v", err)
	}
	if err := guest.engine.revoke(waiting.WaitingID); err == nil {
		t.Fatal("guest could remove its own device")
	}
	if _, err := guest.DecideGuest(waiting.WaitingID, true); err == nil {
		t.Fatal("guest could approve its own request")
	}
	if _, err := host.DecideGuest(waiting.WaitingID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := guest.CheckJoin(); !errors.Is(err, errAdmissionClosed) {
		t.Fatalf("expected rejection, got %v", err)
	}

	second := setupInvite()
	waiting, err = guest.Join(second.Code, binary)
	if err != nil || waiting.WaitingID == "" {
		t.Fatalf("expected pending admission: %v", err)
	}
	code, err := parseCode(second.Code)
	if err != nil {
		t.Fatal(err)
	}
	changed := code
	changed.Fingerprint = strings.Repeat("0", 64)
	if _, err := changed.requestJoin(waiting.WaitingID, "guest", ports[3]); err == nil {
		t.Fatal("certificate mismatch accepted")
	}
	if _, err := host.DecideGuest(waiting.WaitingID, true); err != nil {
		t.Fatal(err)
	}
	public, err := code.requestJoin(waiting.WaitingID, "guest", ports[3])
	if err != nil || len(public.Folders) != 2 {
		t.Fatalf("approved manifest unavailable: %v", err)
	}
	for _, folder := range public.Folders {
		if folder.Path != "" {
			t.Fatal("host local path exposed")
		}
	}
	joined, err := guest.CheckJoin()
	if err != nil || joined.Entry == nil {
		t.Fatalf("guest could not finish setup: %v", err)
	}
	if len(joined.Entry.Project.Folders) != 2 {
		t.Fatal("guest did not configure both project folders")
	}
	if _, err := code.requestJoin(hostState.Sync.DeviceID, "second", ports[3]); err == nil {
		t.Fatal("code was accepted for a different device")
	}

	write := func(file, contents string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	waitFor := func(file, want string) {
		t.Helper()
		deadline := time.Now().Add(40 * time.Second)
		for time.Now().Before(deadline) {
			if contents, err := os.ReadFile(file); err == nil && string(contents) == want {
				return
			}
			time.Sleep(125 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", file)
	}
	guestFolders := joined.Entry.Project.Folders
	for i, folder := range folders {
		waitFor(filepath.Join(guestFolders[i].Path, "baseline.txt"), "already here")
		write(filepath.Join(folder, ".env"), "private fixture")
		write(filepath.Join(folder, "shared.txt"), "host edit")
		waitFor(filepath.Join(guestFolders[i].Path, "shared.txt"), "host edit")
		write(filepath.Join(guestFolders[i].Path, "shared.txt"), "guest edit")
		waitFor(filepath.Join(folder, "shared.txt"), "guest edit")
		if _, err := os.Stat(filepath.Join(guestFolders[i].Path, ".env")); !os.IsNotExist(err) {
			t.Fatal("ignored file was shared")
		}
	}
	hostActivity := &Desktop{root: host.engine.root, library: host.store.Directory}
	guestActivity := &Desktop{root: guest.engine.root, library: guest.store.Directory}
	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, side := range []*App{host, guest} {
			if err := side.engine.publishActivity(); err != nil {
				t.Fatal(err)
			}
		}
		ready := true
		for _, query := range []struct {
			desktop *Desktop
			entryID string
		}{{hostActivity, hostState.Entry.ID}, {guestActivity, joined.Entry.ID}} {
			report, err := query.desktop.ProjectActivity(query.entryID, 7)
			if err != nil {
				t.Fatal(err)
			}
			if len(report) != 2 {
				ready = false
				continue
			}
			for _, person := range report {
				if person.DeviceID != hostState.Sync.DeviceID && person.DeviceID != joined.Sync.DeviceID {
					t.Fatalf("unexpected device: %+v", person)
				}
				for _, file := range person.Files {
					if file.Path != "shared.txt" {
						t.Fatalf("initial inventory or ignored file counted: %+v", file)
					}
				}
				ready = ready && len(person.Files) == 2
			}
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("both devices did not report activity for both folders")
		}
		time.Sleep(125 * time.Millisecond)
	}
	if _, err := guest.RevokeGuest(hostState.Sync.DeviceID); err == nil {
		t.Fatal("guest could revoke another device")
	}
	scanFirstFolder := func(app *App) {
		t.Helper()
		if err := app.engine.active.api(http.MethodPost, "db/scan?folder="+hostState.Entry.Project.Folders[0].ID, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	hostFile := filepath.Join(hostState.Entry.Project.Folders[0].Path, "shared.txt")
	guestFile := filepath.Join(guestFolders[0].Path, "shared.txt")
	guest.Stop()
	write(hostFile, "host offline edit")
	scanFirstFolder(host)
	host.Stop()
	if _, err := guest.OpenProject(joined.Entry.ID, binary); err != nil {
		t.Fatal(err)
	}
	write(guestFile, "guest offline edit")
	scanFirstFolder(guest)
	reopened, err := host.OpenProject(hostState.Entry.ID, binary)
	if err != nil || reopened.Sync.DeviceID != hostState.Sync.DeviceID || len(reopened.Sync.Peers) != 1 {
		t.Fatalf("host could not restore the project and its membership: %v", err)
	}
	for _, side := range []struct {
		app  *App
		id   string
		file string
	}{{host, reopened.Entry.ID, hostFile}, {guest, joined.Entry.ID, guestFile}} {
		desktop := &Desktop{library: side.app.store.Directory}
		deadline := time.Now().Add(40 * time.Second)
		for {
			desktop.scanFileConflicts()
			projects, err := desktop.Projects()
			if err != nil {
				t.Fatal(err)
			}
			conflicts := projects.FileConflicts[side.id]
			if len(conflicts) == 1 && conflicts[0].Original == side.file && len(conflicts[0].Copies) == 1 {
				copyPath := conflicts[0].Copies[0]
				if _, err := os.Stat(copyPath); err != nil {
					t.Fatal(err)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("conflict copy for %s not listed: %+v", side.file, conflicts)
			}
			time.Sleep(125 * time.Millisecond)
		}
	}
	revoked, err := host.RevokeGuest(waiting.WaitingID)
	if err != nil || len(revoked.Sync.Peers) != 0 {
		t.Fatalf("host did not revoke the guest: %v", err)
	}
	for _, folder := range folders {
		write(filepath.Join(folder, "after-revocation.txt"), "must stay on host")
	}
	for _, folder := range reopened.Entry.Project.Folders {
		if err := host.engine.active.api(http.MethodPost, "db/scan?folder="+folder.ID, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, folder := range guestFolders {
		if _, err := os.Stat(filepath.Join(folder.Path, "after-revocation.txt")); !os.IsNotExist(err) {
			t.Fatal("revoked guest received new content")
		}
	}
}
