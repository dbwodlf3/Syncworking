package desktop

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/peerrun"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/sys/windows"
)

// syncedPC is a project device with a real engine.
type syncedPC struct {
	app       *App
	directory string
}

func (pc syncedPC) write(t *testing.T, name, text string) {
	t.Helper()
	file := filepath.Join(pc.directory, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func (pc syncedPC) read(name string) string {
	data, err := os.ReadFile(filepath.Join(pc.directory, filepath.FromSlash(name)))
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// hold opens a file as a running program does, until the test calls release.
func (pc syncedPC) hold(t *testing.T, name string) (release func()) {
	t.Helper()
	path, err := windows.UTF16PtrFromString(filepath.Join(pc.directory, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	file, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { windows.CloseHandle(file) })
	t.Cleanup(release)
	return release
}

// testSyncedPCs returns PCs that share a folder. The first is the Manager's.
func testSyncedPCs(t *testing.T, count int) (projects.Entry, []syncedPC) {
	t.Helper()
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	ports, pcs := &Desktop{library: t.TempDir()}, make([]syncedPC, count)
	for i := range pcs {
		pcs[i].app = testApp(t, fmt.Sprint("pc", i), ports)
	}
	manager := pcs[0].app
	pcs[0].directory = t.TempDir()
	pcs[0].write(t, "first.txt", "first")
	created, err := createSessionProject(manager, "Render", []string{pcs[0].directory}, binary)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < count; i++ {
		result, err := manager.CreateCode("127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		waiting, err := joinSessionProject(pcs[i].app, result.Code, binary)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := manager.DecideGuest(waiting.WaitingID, true); err != nil {
			t.Fatal(err)
		}
		joined, err := pcs[i].app.CheckJoin()
		if err != nil || joined.Entry == nil {
			t.Fatal(err)
		}
		pcs[i].directory = joined.Entry.Project.Folders[0].Path
	}
	for _, pc := range pcs {
		await(t, "first files", func() bool { return pc.read("first.txt") == "first" })
	}
	return *created.Entry, pcs
}

// testRunsBetween lets one of these PCs run commands on another.
func testRunsBetween(t *testing.T, entry projects.Entry, borrower, lender syncedPC) *runPCs {
	t.Helper()
	pcs := testRunPCs(t)
	here, there, folder := borrower.app.engine.active, lender.app.engine.active, entry.Project.Folders[0]
	folder.Path = borrower.directory
	pcs.ws = &taskWorkspace{entry: entry, folder: folder, relative: "."}
	pcs.pc.id = there.deviceID
	pcs.pc.peer.self, pcs.pc.peer.profile = here.deviceID, filepath.Dir(here.manifestDir)
	pcs.pc.peer.entry, pcs.pc.peer.path, pcs.pc.peer.session = entry.ID, folder.Path, here
	pcs.lent.self, pcs.lent.profile, pcs.lent.path, pcs.lent.session = there.deviceID, filepath.Dir(there.manifestDir), lender.directory, there
	pcs.lender.lent.find = func(offer runOffer, _, _ string) (secretPeer, bool) {
		return pcs.lent, offer.From == here.deviceID && offer.To == there.deviceID && offer.Folder == folder.ID
	}
	return pcs
}

// synced runs a command with the current files and waits for its results.
func (pcs *runPCs) synced(t *testing.T, line string) agentapi.PeerRun {
	t.Helper()
	start := time.Now()
	run, err := pcs.borrower.runOnPeer(t.Context(), pcs.ws, agentapi.StartPeerRun{Command: line, Shell: peerrun.Cmd, Device: "Workstation"})
	if err == nil && run.Status == agentapi.RunNeedsApproval {
		run = pcs.follow(t, run.RunID, 50)
	}
	if err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	t.Logf("%.30q took %v, of which the command %.0f ms", line, time.Since(start).Round(time.Millisecond), run.Seconds*1000)
	return run
}

func succeeded(run agentapi.PeerRun) bool {
	return run.Status == agentapi.RunExited && *run.ExitCode == 0
}

// A command sees what was saved just before it, and its results are here when
// it is reported as ended.
func TestPeerRunWithFiles(t *testing.T) {
	entry, synced := testSyncedPCs(t, 2)
	here, there := synced[0], synced[1]
	pcs := testRunsBetween(t, entry, here, there)
	for i := range 6 {
		text := fmt.Sprintf("version %d of the input", i)
		here.write(t, "input.txt", text)
		if run := pcs.synced(t, "copy /y input.txt output.txt >nul& type input.txt"); !succeeded(run) || run.Message != "" || run.Output != text {
			t.Fatalf("%+v, want %q", run, text)
		}
		if got := here.read("output.txt"); got != text {
			t.Fatalf("the result here is %q, want %q", got, text)
		}
	}
	// A copy has the times of its original.
	here.write(t, "original.txt", "from last year")
	setTimes(t, filepath.Join(here.directory, "original.txt"), time.Now().AddDate(-1, 0, 0))
	if output, err := exec.Command("cmd.exe", "/c", "cd /d", here.directory, "&&", "copy", "/y", "original.txt", "input.txt").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if run := pcs.synced(t, "type input.txt& copy /y input.txt copied.txt >nul& copy /y input.txt output.txt >nul"); !succeeded(run) || run.Message != "" || run.Output != "from last year" {
		t.Fatalf("%+v", run)
	}
	for _, name := range []string{"copied.txt", "output.txt"} {
		if got := here.read(name); got != "from last year" {
			t.Fatalf("%s here is %q", name, got)
		}
	}
	for i := range 300 {
		here.write(t, fmt.Sprintf("src/%d/%d.txt", i%20, i), fmt.Sprint("source ", i))
	}
	// The default /dist rule keeps builds local, while the declared
	// results of this fixture have to make the round trip.
	if run := pcs.synced(t, "xcopy /e /i /q src shared-results >nul && rmdir /s /q src && mkdir dist && echo local> dist/artifact.txt && echo log> build.log"); !succeeded(run) || run.Message != "" {
		t.Fatalf("%+v", run)
	}
	files, err := filepath.Glob(filepath.Join(here.directory, "shared-results", "*", "*.txt"))
	if err != nil || len(files) != 300 {
		t.Fatalf("%d results here, %v", len(files), err)
	}
	if left, _ := filepath.Glob(filepath.Join(here.directory, "src", "*", "*.txt")); len(left) != 0 {
		t.Errorf("%d files that the command has deleted are still here", len(left))
	}
	if _, err := os.Stat(filepath.Join(here.directory, "build.log")); !os.IsNotExist(err) {
		t.Error("an ignored file came back: ", err)
	}
	if got := there.read("dist/artifact.txt"); strings.TrimSpace(got) != "local" {
		t.Errorf("expected the build output on the worker: %q", got)
	}
	if _, err := os.Stat(filepath.Join(here.directory, "dist", "artifact.txt")); !os.IsNotExist(err) {
		t.Error("an ignored build output came back:", err)
	}
	// Whatever the engine has written itself is no change for it.
	for _, pc := range synced {
		session, folder := pc.app.engine.active, projects.Folder{ID: pcs.ws.folder.ID, Path: pc.directory}
		rules, _ := session.rulesChanged(folder)
		if found, _, err := session.differences(t.Context(), folder, rules); err != nil || len(found) > 0 {
			t.Errorf("%d paths to read again, %.200v, %v", len(found), found, err)
		}
	}
	if class := priorityClass(t, here.app.engine.active.process); class != windows.BELOW_NORMAL_PRIORITY_CLASS {
		t.Errorf("the priority class of the engine is %#x after the commands", class)
	}

	// Each PC has its own rules. After a change the engine fetches what an earlier
	// one has left out only in a full scan.
	rules := there.read(".stignore")
	there.write(t, ".stignore", rules+"\n/data\n")
	here.write(t, "data/set.txt", "shared later")
	if run := pcs.synced(t, "if exist data (exit 1)"); !succeeded(run) {
		t.Fatalf("%+v", run)
	}
	there.write(t, ".stignore", rules)
	setTimes(t, filepath.Join(there.directory, ".stignore"), time.Now().AddDate(-1, 0, 0))
	if run := pcs.synced(t, `type data\set.txt`); !succeeded(run) || run.Output != "shared later" {
		t.Errorf("%+v", run)
	}

	// A PC that cannot get the files does not run the command on old ones.
	here.write(t, "input.txt", strings.Repeat("late ", 100))
	there.app.engine.stop()
	if run := pcs.synced(t, "type input.txt"); run.Status != agentapi.RunRefused || run.Output != "" {
		t.Errorf("%+v", run)
	}
}

// Python leaves compiled modules next to the sources. They are not synchronized,
// so the engine cannot delete a directory that has them.
func TestPeerRunAfterLeftovers(t *testing.T) {
	entry, synced := testSyncedPCs(t, 2)
	here, there := synced[0], synced[1]
	pcs := testRunsBetween(t, entry, here, there)
	here.write(t, "package/module.py", "print(1)")
	if run := pcs.synced(t, `mkdir package\__pycache__& echo 1> package\__pycache__\module.pyc`); !succeeded(run) || run.Message != "" {
		t.Fatalf("%+v", run)
	}
	if err := os.Rename(filepath.Join(here.directory, "package"), filepath.Join(here.directory, "renamed")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		run := pcs.synced(t, `type renamed\module.py& dir /b package`)
		if !succeeded(run) || !strings.HasPrefix(run.Output, "print(1)") || run.Message != `"Workstation" could not delete what is deleted here, such as "package".` {
			t.Errorf("%+v", run)
		}
	}
}

func TestPeerRunWithFilesInUse(t *testing.T) {
	const soon = 25 * time.Second // The engine itself tries again after a minute.
	entry, synced := testSyncedPCs(t, 2)
	here, there := synced[0], synced[1]
	pcs := testRunsBetween(t, entry, here, there)
	folder, sender, receiver := pcs.ws.folder, here.app.engine.active, there.app.engine.active

	release := there.hold(t, "first.txt")
	here.write(t, "first.txt", "second")
	sequence, unread, err := sender.publishFolder(t.Context(), folder)
	if err != nil || len(unread) > 0 {
		t.Fatal(unread, err)
	}
	reported := 0
	folder.Path = there.directory
	arrive := func(patience time.Duration) (folderLack, error) {
		wait := folderWait{folder: folder, device: sender.deviceID, sequence: sequence}
		return receiver.awaitFolder(t.Context(), wait, patience, func(l folderLack) { reported = l.count() })
	}
	await(t, "attempt to replace the open file", func() bool {
		failed, err := receiver.problems(t.Context(), folder.ID)
		return err == nil && failed["first.txt"] != ""
	})
	lack, err := arrive(3 * time.Second)
	if !errors.Is(err, errFilesStalled) || len(lack.blocked) != 1 || reported != 1 {
		t.Errorf("%+v, %v, %d reported", lack, err, reported)
	} else if name := lack.files()[0]; !strings.HasPrefix(name, "first.txt (") || !strings.Contains(name, "…") || strings.Contains(name, filepath.Base(there.directory)) {
		t.Error(name)
	}
	release()
	if lack, err := arrive(soon); err != nil || lack.count() != 0 || there.read("first.txt") != "second" {
		t.Errorf("%+v, %v, %q", lack, err, there.read("first.txt"))
	}

	release = here.hold(t, "first.txt")
	run := pcs.synced(t, "echo third> first.txt")
	if !succeeded(run) || !strings.HasPrefix(run.Message, `1 files that the command has written are not on this PC yet, such as "first.txt (`) {
		t.Errorf("%+v", run)
	}
	release()
	start := time.Now()
	await(t, "late result", func() bool { return strings.HasPrefix(here.read("first.txt"), "third") })
	if late := time.Since(start); late > soon {
		t.Errorf("the result has arrived %v after the program had closed the file", late)
	}
}

// The Manager's PC can wait for files of a member who has left. A command of
// another member does not need them.
func TestPeerRunOnTheManager(t *testing.T) {
	entry, synced := testSyncedPCs(t, 3)
	manager, guest, away := synced[0], synced[1], synced[2]
	pcs := testRunsBetween(t, entry, guest, manager)
	folder, leaving := entry.Project.Folders[0].ID, away.app.engine.active
	if err := leaving.api(http.MethodPatch, "config/options", map[string]any{"maxSendKbps": 100, "limitBandwidthInLan": true}, nil); err != nil {
		t.Fatal(err)
	}
	away.write(t, "render.bin", strings.Repeat("0123456789abcdef", 1<<20))
	if err := leaving.wait(t.Context(), http.MethodPost, "db/scan?folder="+folder, nil); err != nil {
		t.Fatal(err)
	}
	need := func() int {
		state, err := manager.app.engine.active.folderState(t.Context(), folder)
		if err != nil {
			t.Fatal(err)
		}
		return state.NeedTotalItems
	}
	await(t, "announcement", func() bool { return need() == 1 })
	if err := leaving.process.Kill(); err != nil {
		t.Fatal(err)
	}
	guest.write(t, "input.txt", "from the guest")
	run := pcs.synced(t, "copy /y input.txt output.txt >nul& type input.txt")
	if !succeeded(run) || run.Message != "" || run.Output != "from the guest" || guest.read("output.txt") != run.Output {
		t.Errorf("%+v, the result here is %q", run, guest.read("output.txt"))
	}
	if need() != 1 {
		t.Error("the Manager's PC waited for nothing")
	}
}

func priorityClass(t *testing.T, process *os.Process) (class uint32) {
	t.Helper()
	var err error
	if failed := process.WithHandle(func(handle uintptr) { class, err = windows.GetPriorityClass(windows.Handle(handle)) }); failed != nil || err != nil {
		t.Fatal(failed, err)
	}
	return class
}

func TestHurriedEngine(t *testing.T) {
	engine := exec.Command("cmd.exe", "/c", "pause")
	engine.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.BELOW_NORMAL_PRIORITY_CLASS | windows.CREATE_NO_WINDOW}
	input, err := engine.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	defer engine.Wait()
	defer input.Close()
	var runs borrowing
	session := &syncSession{process: engine.Process}
	first, second := runs.hurry(session), runs.hurry(session)
	first()
	first()
	if class := priorityClass(t, engine.Process); class != windows.NORMAL_PRIORITY_CLASS {
		t.Errorf("priority class %#x while a command waits for the engine", class)
	}
	second()
	if class := priorityClass(t, engine.Process); class != windows.BELOW_NORMAL_PRIORITY_CLASS || len(runs.hurried) != 0 {
		t.Errorf("priority class %#x after the last command, %v", class, runs.hurried)
	}
}
