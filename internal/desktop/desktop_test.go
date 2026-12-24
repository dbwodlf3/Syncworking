package desktop

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/recycle"
)

func TestRemoveProjectKeepsSharedFiles(t *testing.T) {
	library, source := t.TempDir(), t.TempDir()
	file := filepath.Join(source, "work.txt")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := projects.New("Keep files", []string{source})
	if err != nil {
		t.Fatal(err)
	}
	entry := projects.Entry{ID: project.ID, Role: "host", Project: project}
	d := &Desktop{library: library, sessions: map[string]*App{
		entry.ID: {engine: &syncEngine{}, active: &entry},
	}}
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveProject(entry.ID); err != nil {
		t.Fatal(err)
	}
	list, err := d.Projects()
	if err != nil || len(list.Projects) != 0 || len(list.States) != 0 {
		t.Fatalf("project still registered or open: %+v, %v", list, err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatalf("shared file was changed: %q, %v", data, err)
	}
	if err := d.RemoveProject(entry.ID); err != nil {
		t.Fatal(err)
	}
}

// The approval of an SSH key can hold up a disconnect for minutes.
func TestDisconnectEndsSyncBeforeItWaits(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	openFakeSession(t, d, fake, entry)
	d.remoteSetupMu.Lock()
	removed := make(chan error, 1)
	go func() { removed <- d.RemoveProject(entry.ID) }()
	running := true
	for deadline := time.Now().Add(10 * time.Second); running && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		state, err := d.Status(entry.ID)
		running = err != nil || state.Sync.Running
	}
	d.remoteSetupMu.Unlock()
	if err := <-removed; err != nil || running {
		t.Fatalf("syncing while the disconnect waits: %t, %v", running, err)
	}
}

func TestRenameProjectPreservesGuestPath(t *testing.T) {
	library, guestRoot := t.TempDir(), t.TempDir()
	project, err := projects.New("Original", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	entry := projects.Entry{ID: project.ID, Role: "guest", SpaceID: projects.DefaultSpaceID, Project: project.ForSharing()}
	d := &Desktop{library: library, joinRoot: guestRoot}
	if err := d.registry().AssignReceivedFolders(&entry, nil); err != nil {
		t.Fatal(err)
	}
	before := entry.Project.Folders[0]
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	if err := d.RenameProject(entry.ID, "  새 이름  "); err != nil {
		t.Fatal(err)
	}
	saved, err := d.registry().Read(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	savedFolders := saved.Project.Folders
	saved.Project = saved.Project.ForSharing()
	if err := d.registry().AssignReceivedFolders(&saved, savedFolders); err != nil {
		t.Fatal(err)
	}
	if saved.Label() != "새 이름" || saved.Project.Folders[0] != before {
		t.Fatalf("unexpected renamed project: %+v", saved)
	}
}

func TestAddFolderWhileSyncStopped(t *testing.T) {
	base := t.TempDir()
	library := filepath.Join(base, "config", "projects")
	if err := os.MkdirAll(library, 0700); err != nil {
		t.Fatal(err)
	}
	existing, added := t.TempDir(), t.TempDir()
	project, err := projects.New("Existing", []string{existing})
	if err != nil {
		t.Fatal(err)
	}
	project.DisplayName = "Existing display name"
	entry := projects.Entry{ID: project.ID, Role: "host", Project: project}
	d := &Desktop{root: filepath.Join(base, "config", "profiles"), library: library}
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ChangeFolder(entry.ID, existing, ""); err == nil {
		t.Fatal("duplicate folder was accepted")
	}
	state, err := d.ChangeFolder(entry.ID, added, "")
	if err != nil {
		t.Fatal(err)
	}
	if state.Sync.Running || d.lookup(entry.ID) != nil {
		t.Fatal("adding a folder started a synchronization session")
	}
	if _, err := os.Stat(filepath.Join(added, ".stignore")); !os.IsNotExist(err) {
		t.Fatalf("adding a folder while stopped touched shared files: %v", err)
	}
	stored, err := d.registry().Read(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	folders := stored.Project.Folders
	if stored.Project.DisplayName != project.DisplayName || len(folders) != 2 || folders[0] != project.Folders[0] || folders[1].Path != added {
		t.Fatalf("unexpected saved project: %+v", stored.Project)
	}
	if len(stored.PendingFolderAdds) != 1 || stored.PendingFolderAdds[0] != folders[1].ID {
		t.Fatalf("missing pending folder: %v", stored.PendingFolderAdds)
	}
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}
	state, err = d.ChangeFolder(entry.ID, "", folders[1].ID)
	if err != nil || len(state.Entry.Project.Folders) != 1 || len(state.Entry.PendingFolderAdds) != 0 {
		t.Fatalf("could not undo the queued addition: %v", err)
	}
	state, err = d.ChangeFolder(entry.ID, "", folders[0].ID)
	if err != nil || len(state.Entry.Project.Folders) != 0 || !slices.Contains(state.Entry.PendingFolderRemoves, folders[0].ID) {
		t.Fatalf("could not stop sharing: %+v, %v", state.Entry, err)
	}
}

func testDesktop(t *testing.T) *Desktop {
	t.Helper()
	base := t.TempDir()
	library := filepath.Join(base, "app", "projects")
	if err := os.MkdirAll(library, 0700); err != nil {
		t.Fatal(err)
	}
	d := &Desktop{ignoreTemplate: testIgnoreTemplate(t), root: filepath.Join(base, "app", "profiles"), library: library,
		joinRoot: filepath.Join(base, "received"), sessions: map[string]*App{}, failures: map[string]sessionFailure{}, done: make(chan struct{}), callAttention: func() {}}
	t.Cleanup(d.shutdown)
	return d
}

func createTestProject(d *Desktop, name string, folders []string, binary string) (DesktopState, error) {
	return d.CreateProjectWithFolders(projects.DefaultSpaceID, name, folders, nil, binary)
}

// awaitPorts waits until the engines listen. Only that tells another Desktop of
// the same test which ports are taken.
func awaitPorts(t *testing.T, d *Desktop) {
	t.Helper()
	for _, ws := range d.snapshot() {
		awaitPeer(t, "an engine to listen", func() bool { return listeningOnLoopback(ws.engine.syncPort) })
	}
}

// scanFolders has the engine of a project read its folders again. It begins to
// watch a folder beside its first scan. A file that a test saves as soon as the
// folder is open can miss both, and the next scan is an hour away.
func scanFolders(t *testing.T, app *App) {
	t.Helper()
	for _, folder := range app.active.Project.Folders {
		if err := app.engine.active.api(http.MethodPost, "db/scan?folder="+folder.ID, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func createSessionProject(app *App, name string, folders []string, binary string) (DesktopState, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	entry, err := app.store.PrepareHostProject(projects.DefaultSpaceID, name, folders, nil)
	if err != nil {
		return DesktopState{}, err
	}
	return app.startNewProject(entry, binary)
}

func joinSessionProject(app *App, input, binary string) (DesktopState, error) {
	code, err := parseCode(input)
	if err != nil {
		return DesktopState{}, err
	}
	return app.joinInSpace(projects.DefaultSpaceID, code, binary, "")
}

func TestDesktopProjectsAreIndependent(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	host, guest := testDesktop(t), testDesktop(t)
	makeFolder := func(label string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), label)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	firstPath, secondPath, addedPath := makeFolder("source"), makeFolder("reference"), makeFolder("assets")
	if err := os.WriteFile(filepath.Join(firstPath, ".stignore"), []byte(host.ignoreTemplate+"\n/private-draft.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := createTestProject(host, "First", []string{firstPath}, binary)
	if err != nil {
		t.Fatal(err)
	}
	second, err := createTestProject(host, "Second", []string{secondPath}, binary)
	if err != nil {
		t.Fatal(err)
	}
	firstID, secondID := first.Entry.ID, second.Entry.ID
	if first.Sync.DeviceID == second.Sync.DeviceID {
		t.Fatal("projects share a Syncthing device identity")
	}
	awaitPorts(t, host)
	listing, err := host.Projects()
	if err != nil || len(listing.States) != 2 {
		t.Fatalf("both projects should run: %v", err)
	}

	join := func(t *testing.T, id string) (string, DesktopState) {
		t.Helper()
		invite, err := host.CreateCode(id, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		guestID, err := guest.JoinInSpace(projects.DefaultSpaceID, invite.Code, binary)
		if err != nil {
			t.Fatal(err)
		}
		status, err := guest.Status(guestID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := host.DecideGuest(id, status.WaitingID, true); err != nil {
			t.Fatal(err)
		}
		if err := guest.lookup(guestID).refresh(); err != nil {
			t.Fatal(err)
		}
		result, err := guest.Status(guestID)
		if err != nil || result.Entry == nil {
			t.Fatalf("guest admission did not finish: %v", err)
		}
		return guestID, result
	}
	firstGuestID, firstGuest := join(t, firstID)
	untouched, err := host.Status(secondID)
	if err != nil || len(untouched.Sync.Peers) != 0 {
		t.Fatalf("joining First affected Second: %v", err)
	}
	secondGuestID, secondGuest := join(t, secondID)
	if firstGuest.Sync.DeviceID == secondGuest.Sync.DeviceID {
		t.Fatal("guest projects share a device identity")
	}

	touch := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(t *testing.T, description string, condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			if condition() {
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		for _, desktop := range []*Desktop{host, guest} {
			for id, workspace := range desktop.snapshot() {
				status, err := workspace.Status()
				t.Logf("project %.10s sync port %d: %+v error=%v", id, workspace.engine.syncPort, status.Sync, err)
			}
			files, _ := filepath.Glob(filepath.Join(desktop.root, "*", "launcher.log"))
			for _, file := range files {
				data, _ := os.ReadFile(file)
				if len(data) > 2900 {
					data = data[len(data)-2900:]
				}
				t.Logf("%s\n%s", file, data)
			}
		}
		t.Fatalf("timed out: %s", description)
	}
	firstGuestPath := firstGuest.Entry.Project.Folders[0].Path
	if _, err := host.ChangeFolder(secondID, firstPath, ""); !errors.Is(err, projects.ErrFolderOwned) {
		t.Fatal("second project linked first project's folder", err)
	}
	touch(filepath.Join(firstPath, "private-draft.txt"), "first project only")
	touch(filepath.Join(secondPath, "private-draft.txt"), "second project copy")
	wait(t, "second project's independent ignore rules", func() bool {
		data, err := os.ReadFile(filepath.Join(secondGuest.Entry.Project.Folders[0].Path, "private-draft.txt"))
		return err == nil && string(data) == "second project copy"
	})
	touch(filepath.Join(firstPath, "original.txt"), "first")
	wait(t, "original file", func() bool {
		_, err := os.Stat(filepath.Join(firstGuestPath, "original.txt"))
		return err == nil
	})
	if _, err := os.Stat(filepath.Join(firstGuestPath, "private-draft.txt")); !os.IsNotExist(err) {
		t.Fatal("first project's private file was shared", err)
	}
	if _, err := host.ChangeFolder(firstID, addedPath, ""); err != nil {
		t.Fatal(err)
	}
	touch(filepath.Join(addedPath, "new.txt"), "new folder")
	scanFolders(t, host.lookup(firstID))
	var mirroredAdded string
	wait(t, "folder added and shared without a new invitation", func() bool {
		if err := guest.lookup(firstGuestID).refresh(); err != nil {
			t.Log(err)
			return false
		}
		state, err := guest.Status(firstGuestID)
		if err != nil || len(state.Entry.Project.Folders) != 2 {
			return false
		}
		mirroredAdded = state.Entry.Project.Folders[1].Path
		_, err = os.Stat(filepath.Join(mirroredAdded, "new.txt"))
		return err == nil
	})
	host.StopProject(firstID)
	if err := guest.RenameProject(firstGuestID, "Peer renamed"); err != nil {
		t.Fatal(err)
	}
	guestAddedPath := makeFolder("guest-assets")
	touch(filepath.Join(mirroredAdded, "guest-offline.txt"), "guest edit")
	if _, err := guest.ChangeFolder(firstGuestID, "", first.Entry.Project.Folders[0].ID); err != nil {
		t.Fatal(err)
	}
	guest.StopProject(firstGuestID)
	if _, err := guest.ChangeFolder(firstGuestID, guestAddedPath, ""); err != nil {
		t.Fatal(err)
	}
	touch(filepath.Join(guestAddedPath, "guest.txt"), "created while host was offline")
	hostAddedPath := makeFolder("host-assets")
	if _, err := host.ChangeFolder(firstID, hostAddedPath, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := host.OpenProject(firstID, binary); err != nil {
		t.Fatal(err)
	}
	touch(filepath.Join(addedPath, "host-offline.txt"), "host edit")
	touch(filepath.Join(hostAddedPath, "host.txt"), "created while guest was offline")
	scanFolders(t, host.lookup(firstID))
	if _, err := guest.OpenProject(firstGuestID, binary); err != nil {
		t.Fatal(err)
	}
	hasFile := func(path, contents string) bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == contents
	}
	sameFolder := func(left, right string) bool {
		leftInfo, leftErr := os.Stat(left)
		rightInfo, rightErr := os.Stat(right)
		return leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo)
	}
	foldersByName := func(project projects.Project) map[string]string {
		folders := make(map[string]string)
		for _, folder := range project.Folders {
			folders[folder.Name] = folder.Path
		}
		return folders
	}
	wait(t, "both PCs merge their offline edits and shared folder changes", func() bool {
		for _, workspace := range []*App{host.lookup(firstID), guest.lookup(firstGuestID)} {
			if err := workspace.refresh(); err != nil {
				t.Log(err)
				return false
			}
		}
		hostState, hostErr := host.Status(firstID)
		guestState, guestErr := guest.Status(firstGuestID)
		if hostErr != nil || guestErr != nil {
			return false
		}
		hostProject, guestProject := hostState.Entry.Project, guestState.Entry.Project
		hostFolders, guestFolders := foldersByName(hostProject), foldersByName(guestProject)
		return hostProject.Label() == "Peer renamed" && guestProject.Label() == "Peer renamed" &&
			len(hostFolders) == 3 && len(guestFolders) == 3 && hostFolders["source"] == "" &&
			guestFolders["source"] == "" && sameFolder(guestFolders["assets"], mirroredAdded) &&
			sameFolder(hostFolders["assets"], addedPath) && sameFolder(hostFolders["host-assets"], hostAddedPath) &&
			sameFolder(guestFolders["guest-assets"], guestAddedPath) &&
			hasFile(filepath.Join(hostFolders["guest-assets"], "guest.txt"), "created while host was offline") &&
			hasFile(filepath.Join(guestFolders["host-assets"], "host.txt"), "created while guest was offline") &&
			hasFile(filepath.Join(addedPath, "guest-offline.txt"), "guest edit") &&
			hasFile(filepath.Join(mirroredAdded, "host-offline.txt"), "host edit")
	})
	if _, err := os.Stat(filepath.Join(firstGuestPath, "original.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(firstPath, "original.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := host.RevokeGuest(firstID, firstGuest.Sync.DeviceID); err != nil {
		t.Fatal(err)
	}

	host.StopProject(firstID)
	reopened, err := host.OpenProject(firstID, binary)
	if err != nil || len(reopened.Entry.Project.Folders) != 3 || len(reopened.Sync.Peers) != 0 {
		t.Fatalf("first project state lost: %v", err)
	}
	other, err := guest.Status(secondGuestID)
	if err != nil || !other.Sync.Running {
		t.Fatalf("second guest project stopped: %v", err)
	}
	touch(filepath.Join(secondPath, "other.txt"), "second remains connected")
	wait(t, "revoking First leaves Second sharing", func() bool {
		_, err := os.Stat(filepath.Join(secondGuest.Entry.Project.Folders[0].Path, "other.txt"))
		return err == nil
	})
	t.Run("disconnect and rejoin just the receiving PC", func(t *testing.T) {
		useRecycleBin := recycle.Supported && os.Getenv("SYNCWORKING_TEST_RECYCLEBIN") == "1"
		copy, err := guest.ProjectLocalCopy(secondGuestID)
		if err != nil || (useRecycleBin && copy.Path == "") {
			t.Fatal(copy, err)
		}
		if err := guest.RemoveProject(secondGuestID); err != nil {
			t.Fatal(err)
		}
		oldFolder := secondGuest.Entry.Project.Folders[0].Path
		if _, err := os.Stat(filepath.Join(oldFolder, "other.txt")); err != nil {
			t.Fatal(err)
		}
		if useRecycleBin {
			moved, err := guest.RecycleLocalCopy(copy)
			if err != nil || moved.Moved == 0 || moved.BlockedPath != "" {
				t.Fatal(moved, err)
			}
			if _, err := os.Stat(copy.Path); !os.IsNotExist(err) {
				t.Fatalf("receiver copy still exists: %v", err)
			}
		} else {
			// Exercise re-enrollment on every builder without using a real
			// desktop Recycle Bin. Keep the old copy in the test directory.
			root, err := os.OpenRoot(guest.joinRoot)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := root.Rename(secondGuest.Entry.StorageDirectory, "disconnected"); err != nil {
				t.Fatal(err)
			}
		}
		remote, err := host.Status(secondID)
		if err != nil || !remote.Sync.Running || !hasFile(filepath.Join(secondPath, "other.txt"), "second remains connected") {
			t.Fatalf("other device's project changed: %v", err)
		}
		// Another project can claim the vacated location before the guest rejoins.
		marker := filepath.Join(oldFolder, ".stfolder")
		if err := os.MkdirAll(marker, 0700); err != nil {
			t.Fatal(err)
		}
		newOwner, err := guest.registry().PrepareHostProject(projects.DefaultSpaceID, "New owner", []string{oldFolder}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := guest.registry().Save(newOwner); err != nil {
			t.Fatal(err)
		}
		_, rejoined := join(t, secondID)
		received := filepath.Join(rejoined.Entry.Project.Folders[0].Path, "other.txt")
		wait(t, "rejoining downloads the remote copy", func() bool {
			if !hasFile(filepath.Join(secondPath, "other.txt"), "second remains connected") {
				t.Fatal("rejoining propagated a local cleanup to the other device")
			}
			return hasFile(received, "second remains connected")
		})
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("rejoining changed the new owner's folder marker: %v", err)
		}
	})
}
