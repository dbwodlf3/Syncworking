package desktop

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
	"golang.org/x/sys/windows"
)

// recordedScans notes what the engine is asked to read again.
type recordedScans struct {
	http.RoundTripper
	paths [][]string
	looks int // At the whole index.
}

func (r *recordedScans) RoundTrip(request *http.Request) (*http.Response, error) {
	if strings.HasSuffix(request.URL.Path, "/db/browse") {
		r.looks++
	}
	if strings.HasSuffix(request.URL.Path, "/db/scan") {
		paths := request.URL.Query()["sub"]
		for i := range paths {
			paths[i] = filepath.ToSlash(paths[i])
		}
		slices.Sort(paths)
		r.paths = append(r.paths, paths)
	}
	return r.RoundTripper.RoundTrip(request)
}

// Compares with a full scan, which finds whatever the shorter way has missed.
func TestPublishFolder(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING")
	}
	app := testApp(t, "host", &Desktop{library: t.TempDir()})
	app.engine.apiTimeout = time.Minute
	pc, elsewhere := syncedPC{app: app, directory: t.TempDir()}, syncedPC{directory: t.TempDir()}
	path := func(name string) string { return filepath.Join(pc.directory, filepath.FromSlash(name)) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := range 300 {
		pc.write(t, fmt.Sprintf("src/package%d/file%d.go", i%20, i), fmt.Sprint(i))
	}
	pc.write(t, "config/app.json", "broken")
	pc.write(t, "config.good/app.json", "good")
	pc.write(t, "data/set.txt", "not shared at first")
	pc.write(t, "old.txt", "from last year")
	elsewhere.write(t, "assets/deep/model.bin", "model")
	elsewhere.write(t, "tools/run.cmd", "rem")
	old := time.Now().AddDate(-1, 0, 0)
	for _, name := range []string{"assets/deep/model.bin", "assets/deep", "tools/run.cmd", "tools"} {
		setTimes(t, filepath.Join(elsewhere.directory, filepath.FromSlash(name)), old)
	}
	setTimes(t, path("old.txt"), old)
	setTimes(t, path("config.good/app.json"), old)
	template := strings.ReplaceAll(testIgnoreTemplate(t), "\r\n", "\n")
	rules := strings.Replace(template, projectRulesMarker+"\n", projectRulesMarker+"\n/data\n(?i)!/reports/kept.log\n", 1)
	pc.write(t, ".stignore", rules)
	created, err := createSessionProject(app, "Render", []string{pc.directory}, binary)
	must(err)
	app.invite.close()

	folder := created.Entry.Project.Folders[0]
	var session, publisher *syncSession
	var scans *recordedScans
	open := func() {
		session = app.engine.active
		client := *session.client
		scans = &recordedScans{RoundTripper: client.Transport}
		client.Transport = scans
		publisher = &syncSession{url: session.url, key: session.key, client: &client, done: session.done, started: session.started, apiTimeout: time.Minute}
		noted, _ := session.published.Load(folder.ID)
		publisher.published.Store(folder.ID, noted)
	}
	open()
	// The watcher of the engine could take up some of the changes before publish does.
	must(session.api(http.MethodPatch, "config/folders/"+folder.ID, map[string]bool{"fsWatcherEnabled": false}, nil))
	scan := func() (state folderState) {
		t.Helper()
		must(session.wait(t.Context(), http.MethodPost, "db/scan?folder="+url.QueryEscape(folder.ID), nil))
		state, err := session.folderState(t.Context(), folder.ID)
		must(err)
		return state
	}
	publish := func() (sequence int64, unread []string) {
		t.Helper()
		scans.paths, scans.looks = nil, 0
		sequence, unread, err := publisher.publishFolder(t.Context(), folder)
		must(err)
		return sequence, unread
	}
	run := func(name string, args ...string) {
		t.Helper()
		command := exec.Command(name, args...)
		command.Dir = pc.directory
		// Robocopy tells with a small code what it has copied.
		if output, err := command.CombinedOutput(); err != nil && (name != "robocopy" || command.ProcessState.ExitCode() >= 8) {
			t.Fatalf("%s: %v, %s", name, err, output)
		}
	}
	if publish(); fmt.Sprint(scans.paths) != "[[.stfolder]]" {
		t.Errorf("does not wait until the engine has read a new folder, but reads %q again", scans.paths)
	}
	// Only the paths in want are read again, once, and they are enough.
	check := func(name string, shared bool, change func(), want ...string) {
		t.Helper()
		before := scan()
		change()
		start := time.Now()
		sequence, unread := publish()
		quick := time.Since(start)
		if got := scans.paths; len(got) > 1 || !slices.Equal(slices.Concat(got...), want) {
			t.Errorf("%s: reads %.300q again, want %q", name, got, want)
		}
		after := scan()
		if sequence != after.Sequence || (sequence > before.Sequence) != shared || len(unread) > 0 {
			t.Errorf("%s: %d entries published, a full scan found %d, unread %q", name, sequence-before.Sequence, after.Sequence-before.Sequence, unread)
		}
		t.Logf("%s: %v", name, quick.Round(time.Millisecond))
	}
	step := func(name string, change func(), want ...string) {
		t.Helper()
		check(name, len(want) > 0, change, want...)
	}
	step("nothing", func() {})
	step("edit", func() { pc.write(t, "src/package1/file1.go", "edited") }, "src/package1/file1.go")
	if publish(); scans.looks != 1 {
		t.Errorf("%d looks at the index without a change", scans.looks)
	}
	pc.write(t, "src/package1/file1.go", "edited twice")
	if publish(); scans.looks != 1 {
		t.Errorf("%d looks at the index for an edit", scans.looks)
	}
	step("same size and an old time", func() {
		pc.write(t, "src/package2/file2.go", "9")
		setTimes(t, path("src/package2/file2.go"), old)
	}, "src/package2/file2.go")
	step("new directories", func() {
		pc.write(t, "docs/guide/start.md", "start")
		must(os.Mkdir(path("empty"), 0700))
	}, "docs", "empty")
	step("copies of an old file", func() {
		run("cmd.exe", "/c", "copy", "/y", "old.txt", "copied.txt")
		run("cmd.exe", "/c", "copy", "/y", "old.txt", `src\package2\file22.go`)
	}, "copied.txt", "src/package2/file22.go")
	mirror := func() {
		run("robocopy", filepath.Join(elsewhere.directory, "tools"), `src\package8`, "/e", "/copy:dat", "/dcopy:dat")
	}
	step("a directory with the times of its original", mirror, "src/package8/run.cmd")
	must(os.Remove(path("src/package8/run.cmd")))
	step("the same copy, after the engine has seen it deleted", mirror, "src/package8/run.cmd")
	step("moved here", func() { must(os.Rename(filepath.Join(elsewhere.directory, "assets"), path("assets"))) }, "assets")
	step("renamed", func() { must(os.Rename(path("src/package3"), path("src/renamed"))) }, "src/package3", "src/renamed")
	step("another directory with the same name", func() {
		must(os.Rename(path("config"), path("config.bad")))
		must(os.Rename(path("config.good"), path("config")))
	}, "config.bad", "config.good", "config/app.json")
	step("directory in place of a file", func() {
		must(os.Remove(path("src/package6/file6.go")))
		pc.write(t, "src/package6/file6.go/part.go", "part")
	}, "src/package6/file6.go")
	step("file in place of a directory", func() {
		must(os.RemoveAll(path("src/package7")))
		pc.write(t, "src/package7", "a file")
	}, "src/package7")
	step("deleted", func() {
		must(os.Remove(path("src/package4/file4.go")))
		must(os.RemoveAll(path("src/package5")))
		must(os.RemoveAll(path("assets")))
	}, "assets", "src/package4/file4.go", "src/package5")
	step("not shared", func() { pc.write(t, "data/set.txt", "still not shared") })
	step("an exception", func() { pc.write(t, "reports/kept.log", "shared") }, "reports")
	step("only upper and lower case", func() { must(os.Rename(path("docs/guide"), path("docs/Guide"))) }, "docs/Guide", "docs/guide")
	check("what only the engine recognizes as not shared", false, func() {
		pc.write(t, "src/package1/node_modules/library/index.js", "library")
		pc.write(t, "old.txt~", "backup")
	}, "old.txt~", "src/package1/node_modules")
	step("the same once more", func() {})
	check("a change there", false, func() { pc.write(t, "src/package1/node_modules/library/index.js", "a new version") }, "src/package1/node_modules")
	step("many files in one place", func() {
		for i := range 400 {
			pc.write(t, fmt.Sprintf("generated/%d/%d.txt", i%80, i), "text")
		}
	}, "generated")
	step("many files everywhere", func() {
		for i := range 300 {
			if i%20 > 8 {
				pc.write(t, fmt.Sprintf("src/package%d/file%d.go", i%20, i), "all of them")
			}
		}
	}, "")
	step("a rule less", func() {
		pc.write(t, ".stignore", strings.Replace(rules, "\n/data\n", "\n", 1))
		setTimes(t, path(".stignore"), old)
	}, "")
	for name, want := range map[string]bool{
		"src/package1/file1.go": true, "docs/Guide/start.md": true, "src/renamed/file3.go": true, "src/package3/file3.go": false, "src/package5/file5.go": false,
		"assets/deep/model.bin": false, "generated/79/79.txt": true, "data/set.txt": true, "reports/kept.log": true, "src/package8/run.cmd": true, "old.txt~": false,
	} {
		if _, ok := session.indexedFile(folder.ID, name); ok != want {
			t.Errorf("%s in the index: %v", name, !want)
		}
	}

	// The engine gives a directory the usual name first and reads it later.
	pc.write(t, "Cafe\u0301/Entre\u0301e/menu.txt", "menu")
	sequence, _ := publish()
	if got := fmt.Sprint(scans.paths); sequence != scan().Sequence || got != "[[Cafe\u0301] [Caf\u00e9/Entre\u0301e] [Caf\u00e9/Entr\u00e9e/menu.txt]]" {
		t.Errorf("a full scan found more in a directory from a Mac than %+q", got)
	}
	if _, ok := session.indexedFile(folder.ID, "Caf\u00e9/Entr\u00e9e/menu.txt"); !ok {
		t.Error("the content of a directory from a Mac is missing")
	}

	// Programs have an old file and a new one for themselves.
	inUse := []string{`src\package1\file1.go`, `src\package1\new.go`}
	var files []windows.Handle
	for _, name := range inUse {
		pc.write(t, name, "edited again")
		text, err := windows.UTF16PtrFromString(path(name))
		must(err)
		file, err := windows.CreateFile(text, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		must(err)
		files = append(files, file)
	}
	if _, unread := publish(); !slices.Equal(unread, inUse) {
		t.Errorf("unread %q", unread)
	}
	for _, file := range files {
		must(windows.CloseHandle(file))
	}
	if sequence, unread := publish(); len(unread) > 0 || sequence != scan().Sequence {
		t.Errorf("%q still unread", unread)
	}

	// An edit while Syncworking was closed, and other rules right after the start.
	app.Stop()
	pc.write(t, "src/package1/file1.go", "edited in between")
	setTimes(t, path("src/package1/file1.go"), old)
	if _, err := app.OpenProject(created.Entry.ID, binary); err != nil {
		t.Fatal(err)
	}
	open()
	pc.write(t, ".stignore", strings.Replace(rules, "\n/data\n", "\n/generated\n", 1))
	setTimes(t, path(".stignore"), old.AddDate(-1, 0, 0)) // The engine overlooks a file with the time that it knows.
	if sequence, _ := publish(); sequence != scan().Sequence {
		t.Error("published before the engine had read the folder")
	}
	if _, ok := session.indexedFile(folder.ID, "generated/79/79.txt"); ok {
		t.Error("the engine has not applied the new rules to all files")
	}

	pause := func(paused bool) {
		must(session.api(http.MethodPatch, "config/folders/"+folder.ID, map[string]bool{"paused": paused}, nil))
	}
	pause(true)
	if _, _, err := publisher.publishFolder(t.Context(), folder); !errors.Is(err, errFolderPaused) {
		t.Errorf("a paused folder: %v", err)
	}
	pause(false)

	must(os.RemoveAll(path(".stfolder")))
	pc.write(t, "src/package1/file1.go", "edited without the marker")
	if _, _, err := publisher.publishFolder(t.Context(), folder); err == nil || !strings.Contains(err.Error(), "marker") {
		t.Errorf("a folder that the engine does not read: %v", err)
	}
	must(os.Mkdir(path(".stfolder"), 0700))
	if sequence, _ := publish(); sequence != scan().Sequence {
		t.Error("the engine has not read the folder again after an error")
	}
}

// Before its first scan the engine knows nothing of what was saved while it did
// not run. It fetches files only after that scan, and a request to scan waits for
// them.
func TestPublishWaitsForTheFirstScan(t *testing.T) {
	folder := projects.Folder{ID: "folder", Path: t.TempDir()}
	for state, want := range map[string]int{"idle": 1, "scanning": 1, "sync-waiting": 1, "sync-preparing": 0, "syncing": 0} {
		scans := 0
		session := scriptedEngine(func(endpoint string, _ *http.Request) any {
			switch endpoint {
			case "db/scan":
				scans++
			case "db/browse":
				return []string{}
			}
			return folderState{State: state}
		}).session()
		for range 2 {
			if _, _, err := session.publishFolder(t.Context(), folder); err != nil {
				t.Fatal(state, err)
			}
		}
		if scans != want {
			t.Errorf("%s: waits for %d scans, want %d", state, scans, want)
		}
	}
}

// An agent can put a backup in the place of a folder and start a command at once.
// What is missing in the backup must not count as deleted.
func TestPublishStopsForAReplacedFolder(t *testing.T) {
	base := t.TempDir()
	place := func(name string) string { return filepath.Join(base, name) }
	for _, name := range []string{"profile", "Project", "backup"} {
		if err := os.Mkdir(place(name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	folder := projects.Folder{ID: "folder", Path: place("Project")}
	var index []indexEntry
	var scans []string
	state := "idle"
	session := scriptedEngine(func(endpoint string, r *http.Request) any {
		switch endpoint {
		case "db/scan":
			scans = append(scans, r.URL.Query()["sub"]...)
		case "db/browse":
			return index
		}
		return folderState{State: state}
	}).session()
	session.manifestDir = filepath.Join(place("profile"), "manifest")
	identities, err := readFolderIdentities(place("profile"))
	if err != nil {
		t.Fatal(err)
	}
	identities.remember(sharedFolders{folders: []projects.Folder{folder}})
	publishes := func(name string, want error, read ...string) {
		t.Helper()
		scans = nil
		if _, _, err := session.publishFolder(t.Context(), folder); !errors.Is(err, want) || !slices.Equal(scans, read) {
			t.Errorf("%s: the engine reads %q, %v; want %q, %v", name, scans, err, read, want)
		}
	}
	publishes("the folder", nil, ".stfolder")
	index = []indexEntry{{Name: "report.txt", Type: "FILE_INFO_TYPE_FILE", Size: 3}}
	replace := func(with, former string) {
		t.Helper()
		if err := errors.Join(os.Rename(place("Project"), place(former)), os.Rename(place(with), place("Project"))); err != nil {
			t.Fatal(err)
		}
	}
	replace("backup", "original")
	publishes("a backup", errFolderPaused)
	// With a marker again, the engine would read everything there.
	state = "error"
	publishes("a backup in place of a folder without a marker", errFolderPaused)
	state = "idle"
	replace("original", "backup")
	publishes("the original with a deleted file", nil, "report.txt")
	if err := os.Rename(place("Project"), place("original")); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, place("Project"), place("backup"))
	publishes("a link to the backup", errFolderPaused)
}

// A new member starts every folder again. Until the engine has answered that
// request, it reports scans as done that it has not finished.
func TestPublishDuringAChangeOfTheSettings(t *testing.T) {
	folder := projects.Folder{ID: "folder", Path: t.TempDir()}
	putFixture(t, filepath.Join(folder.Path, "report.txt"), "new")
	var session *syncSession
	var scans []string
	started, changed := make(chan struct{}), make(chan error, 1)
	var answered atomic.Bool
	state := folderState{State: "idle", Sequence: 7}
	session = scriptedEngine(func(endpoint string, r *http.Request) any {
		switch endpoint {
		case "config":
			close(started)
			time.Sleep(200 * time.Millisecond)
			answered.Store(true)
		case "db/scan":
			scans = append(scans, r.URL.Query()["sub"]...)
			if len(scans) == 2 {
				go func() { changed <- session.api(http.MethodPut, "config", nil, nil) }()
				<-started
			} else if len(scans) > 2 && answered.Load() {
				state.Sequence = 8
			}
		case "db/browse":
			return []string{}
		}
		return state
	}).session()
	sequence, _, err := session.publishFolder(t.Context(), folder)
	if want := []string{".stfolder", "report.txt", ".stfolder", "report.txt"}; err != nil || sequence != 8 || !slices.Equal(scans, want) {
		t.Errorf("published %d after the engine was asked to read %q, %v, want %q", sequence, scans, err, want)
	}
	if err := <-changed; err != nil {
		t.Error(err)
	}
}

// The engine forgets its errors when a folder starts again.
func TestPublishWhatWasUnread(t *testing.T) {
	folder := projects.Folder{ID: "folder", Path: t.TempDir()}
	putFixture(t, filepath.Join(folder.Path, "report.xlsx"), "new")
	open := true
	var scans []string
	session := scriptedEngine(func(endpoint string, r *http.Request) any {
		switch endpoint {
		case "db/scan":
			scans = append(scans, r.URL.Query()["sub"]...)
		case "db/browse":
			return []string{}
		case "folder/errors":
			if open {
				return map[string]any{"errors": []map[string]string{{"path": "report.xlsx", "error": "open: in use"}}}
			}
		}
		return folderState{State: "idle"}
	}).session()
	if _, unread, err := session.publishFolder(t.Context(), folder); err != nil || !slices.Equal(unread, []string{"report.xlsx"}) || !slices.Equal(scans, []string{".stfolder", "report.xlsx"}) {
		t.Fatalf("the engine reads %q, unread %q, %v", scans, unread, err)
	}
	open, scans = false, nil
	if _, _, err := session.publishFolder(t.Context(), folder); err != nil || !slices.Equal(scans, []string{"report.xlsx"}) {
		t.Errorf("the engine reads %q, %v", scans, err)
	}
}
