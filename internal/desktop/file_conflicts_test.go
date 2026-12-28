package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// scanFileConflicts scans every project now.
func (d *Desktop) scanFileConflicts() { d.scanDueConflicts(make(map[string]time.Time)) }

func TestConflictScansRest(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Notes")
	due := make(map[string]time.Time)
	// The copies that are listed when the project still has an hour to rest.
	listed := func() (copies []string) {
		t.Helper()
		if err := d.registry().Save(entry); err != nil {
			t.Fatal(err)
		}
		due[entry.ID] = time.Now().Add(time.Hour)
		d.scanDueConflicts(due)
		files, _ := d.projectConflicts(entry.ID)
		for _, file := range files {
			copies = append(copies, filepath.Base(file.Copies[0])[:1])
		}
		return copies
	}
	conflict := func(folder, name string) string {
		t.Helper()
		path := filepath.Join(folder, name+".sync-conflict-20261204-101000-AAAAAAA.txt")
		putFixture(t, path, "copy")
		return path
	}
	folder, added := entry.Project.Folders[0].Path, t.TempDir()
	first := conflict(folder, "a")
	if got := listed(); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("first scan listed %q", got)
	}
	conflict(folder, "b")
	conflict(added, "c")
	if got := listed(); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("scanned a project that rests: %q", got)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	if got := listed(); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("after a copy was removed: %q", got)
	}
	entry.Project.Folders = append(entry.Project.Folders, projects.Folder{ID: entry.ID + "-02", Name: "Added", Path: added})
	if got := listed(); len(got) != 2 {
		t.Fatalf("after a folder was added: %q", got)
	}
	entry.Project.Folders = entry.Project.Folders[:1]
	if got := listed(); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("after a folder was removed: %q", got)
	}
	// A small, fast project used to walk every directory on every tick.
	delete(due, entry.ID)
	start := time.Now()
	d.scanDueConflicts(due)
	if due[entry.ID].Before(start.Add(5*time.Minute)) || due[entry.ID].After(time.Now().Add(10*time.Minute)) {
		t.Fatalf("unexpected safety interval %v", due[entry.ID].Sub(start))
	}
	if err := d.registry().Remove(entry.ID); err != nil {
		t.Fatal(err)
	}
	d.scanDueConflicts(due)
	if _, listed := d.conflictSnapshot(entry.ID); listed || len(due) != 0 {
		t.Fatal("kept the conflicts of a removed project")
	}
}

func TestConflictAuditBatches(t *testing.T) {
	a := startActivity(t, 2)
	d, id := a.d, a.entry.ID
	engine := &syncEngine{active: a.syncSession}
	d.sessions[id] = &App{engine: engine}
	t.Cleanup(func() { delete(d.sessions, id) })
	due := make(map[string]time.Time)
	d.scanDueConflicts(due)
	firstDeadline := due[id]

	const first = "docs/notes.sync-conflict-20261204-101000-AAAAAAA.md"
	const second = "docs/notes.sync-conflict-20261204-102000-BBBBBBB.md"
	a.save(0, "docs/notes.md", "ours")
	a.publish()
	if len(a.conflictChanges) != 0 {
		t.Fatal("ordinary saves queued a conflict scan")
	}
	// The other directory and second share have no notifications yet.
	folder := a.project.Folders[0]
	for _, name := range []string{filepath.Join(folder.Path, "other", filepath.Base(first)), filepath.Join(a.project.Folders[1].Path, filepath.Base(second))} {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		putFixture(t, name, "missed")
	}
	a.save(0, first, "first")
	a.save(0, second, "second")
	a.log(changeEvent("RemoteChangeDetected", folder.ID, first, "modified", a.editTime()))
	a.publish()
	if dirs := a.conflictChanges[folder.ID]; len(dirs) != 1 || !dirs["docs"] {
		t.Fatalf("did not combine notifications: %v", dirs)
	}
	engine.mu.Lock()
	d.scanDueConflicts(due)
	engine.mu.Unlock()
	if len(a.conflictChanges) == 0 {
		t.Fatal("dropped hints while the engine was busy")
	}
	d.scanDueConflicts(due)
	files, _ := d.projectConflicts(id)
	if len(files) != 1 || len(files[0].Copies) != 2 || files[0].Missing || len(a.conflictChanges) != 0 {
		t.Fatalf("expected only the notified directory: %v", files)
	}
	if err := os.Remove(filepath.Join(folder.Path, first)); err != nil {
		t.Fatal(err)
	}
	a.log(changeEvent("RemoteChangeDetected", folder.ID, first, "deleted", a.editTime()))
	a.publish()
	d.scanDueConflicts(due)
	now, _ := d.projectConflicts(id)
	if len(now) != 1 || len(now[0].Copies) != 1 || len(files[0].Copies) != 2 {
		t.Fatalf("deletion changed the wrong snapshot: %v, %v", files, now)
	}
	if err := os.Remove(now[0].Original); err != nil {
		t.Fatal(err)
	}
	d.scanDueConflicts(due)
	if files, _ := d.projectConflicts(id); len(files) != 1 || !files[0].Missing {
		t.Fatalf("an original was deleted before its notification: %v", files)
	}
	if due[id] != firstDeadline {
		t.Fatal("notifications postponed the safety scan")
	}
	due[id] = time.Now()
	d.scanDueConflicts(due)
	if files, _ := d.projectConflicts(id); len(files) != 3 {
		t.Fatalf("missed notifications were not recovered: %v", files)
	}
}

func TestConflictHintsFromSyncthing(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING to a Syncthing 2.x executable")
	}
	d := testDesktop(t)
	root := t.TempDir()
	state, err := createTestProject(d, "Notes", []string{root}, binary)
	if err != nil {
		t.Fatal(err)
	}
	id := state.Entry.ID
	ws := d.lookup(id)
	folder := state.Entry.Project.Folders[0]
	due := make(map[string]time.Time)
	d.scanDueConflicts(due)
	deadline := due[id]
	session := ws.engine.active
	const copyName = "notes.sync-conflict-20261204-101000-AAAAAAA.md"
	for _, dir := range []string{"docs", "notes & drafts"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
		putFixture(t, filepath.Join(root, dir, copyName), "copy")
		session.scanHandoff(folder.ID, dir+"/"+copyName)
	}
	awaitPeer(t, "conflict hints from the engine", func() bool {
		if err := ws.refresh(); err != nil {
			t.Fatal(err)
		}
		d.scanDueConflicts(due)
		files, _ := d.projectConflicts(id)
		return len(files) == 2
	})
	if deadline != due[id] {
		t.Fatal("had to walk the tree to find notified copies")
	}
}

func TestProjectFileConflictsTracksCopies(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "notes")
	archive := filepath.Join(root, ".stversions")
	for _, dir := range []string{sub, archive} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	first := filepath.Join(sub, "회의.sync-conflict-20261204-101000-AAAAAAA.md")
	second := filepath.Join(sub, "회의.sync-conflict-20261204-102000-BBBBBBB.md")
	for _, path := range []string{first, second, filepath.Join(archive, filepath.Base(first)), filepath.Join(sub, "mentions.sync-conflict-not-a-copy.md")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	desktop := &Desktop{library: t.TempDir()}
	project, err := projects.New("Notes", []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if err := desktop.registry().Save(projects.Entry{ID: project.ID, Role: "host", Project: project}); err != nil {
		t.Fatal(err)
	}
	listConflicts := func() []FileConflict {
		t.Helper()
		desktop.scanFileConflicts()
		projects, err := desktop.Projects()
		if err != nil || projects.SearchingConflicts {
			t.Fatalf("searching after a search: %v, %v", projects.SearchingConflicts, err)
		}
		return projects.FileConflicts[project.ID]
	}
	if list, err := desktop.Projects(); err != nil || !list.SearchingConflicts {
		t.Fatalf("searching before the first search: %v, %v", list.SearchingConflicts, err)
	}
	want := []FileConflict{{Original: filepath.Join(sub, "회의.md"), Copies: []string{first, second}, Missing: true}}
	if got := listConflicts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("conflicts = %+v, want %+v", got, want)
	}
	if err := os.WriteFile(want[0].Original, nil, 0600); err != nil {
		t.Fatal(err)
	}
	want[0].Missing = false
	if got := listConflicts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("conflicts = %+v, want %+v", got, want)
	}
	for _, path := range []string{first, second} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if got := listConflicts(); len(got) != 0 {
		t.Fatalf("removed copies still listed: %+v", got)
	}
}

type folderLauncher struct {
	fileLauncher
	path string
}

func (l *folderLauncher) ShowInFolder(path string) error {
	l.path = path
	return nil
}

func TestOpenAndCompareConflictFiles(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "notes.txt")
	copyPath := filepath.Join(root, "notes.sync-conflict-20261204-101000-AAAAAAA.txt")
	other := filepath.Join(root, "other.txt")
	for path, text := range map[string]string{original: "공통\r\n원본\r\n", copyPath: "공통\n사본\n", other: "unrelated"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	desktop := &Desktop{library: t.TempDir()}
	project, err := projects.New("Notes", []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if err := desktop.registry().Save(projects.Entry{ID: project.ID, Role: "host", Project: project}); err != nil {
		t.Fatal(err)
	}
	desktop.scanFileConflicts()
	opened, err := desktop.OpenConflictFile(project.ID, original, false)
	if err != nil || opened.Mode != "text" || opened.Text != "공통\r\n원본\r\n" {
		t.Fatalf("open original = %+v, %v", opened, err)
	}
	compared, err := desktop.CompareConflictFiles(project.ID, original, copyPath)
	want := []diff.Line{
		{OriginalLine: 1, CopyLine: 1, Kind: "context", Text: "공통"},
		{OriginalLine: 2, CopyLine: 0, Kind: "original", Text: "원본"},
		{OriginalLine: 0, CopyLine: 2, Kind: "copy", Text: "사본"},
		{OriginalLine: 3, CopyLine: 3, Kind: "context", Text: ""},
	}
	if err != nil || compared.Mode != "diff" || !reflect.DeepEqual(compared.Hunks, [][]diff.Line{want}) {
		t.Fatalf("compare = %+v, %v", compared, err)
	}
	for name, version := range map[string]FileVersion{original: compared.Original, copyPath: compared.Copy} {
		if info, err := os.Stat(name); err != nil || version.Size != info.Size() || !version.Modified.Equal(info.ModTime()) {
			t.Errorf("%s was described as %+v: %v", filepath.Base(name), version, err)
		}
	}
	if _, err := desktop.CompareConflictFiles(project.ID, original, other); err == nil {
		t.Fatal("accepted an unrelated file for comparison")
	}
	if _, err := desktop.OpenConflictFile(project.ID, other, false); err == nil {
		t.Fatal("opened a file outside the conflict list")
	}
	shown := &folderLauncher{}
	desktop.launcher = shown
	if err := desktop.ShowConflictFile(project.ID, copyPath); err != nil || filepath.Base(shown.path) != filepath.Base(copyPath) {
		t.Fatalf("showed %q: %v", shown.path, err)
	}
	if err := desktop.ShowConflictFile(project.ID, other); err == nil {
		t.Fatal("showed a file outside the conflict list")
	}
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	if _, err := desktop.OpenConflictFile(project.ID, original, false); err == nil {
		t.Fatal("opening a missing original succeeded")
	}
}

func TestConflictPrivacyAndDirectoryLinks(t *testing.T) {
	d := &Desktop{library: t.TempDir()}
	entry := registerAgentProject(t, d, "Notes")
	root := entry.Project.Folders[0].Path
	link := filepath.Join(root, "notes")
	archive := filepath.Join(root, "archive")
	private := filepath.Join(root, ".Codex")
	for _, dir := range []string{link, archive, private} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const copyName = "meeting.sync-conflict-20261204-101000-AAAAAAA.txt"
	original, copyPath := filepath.Join(link, "meeting.txt"), filepath.Join(link, copyName)
	for _, name := range []string{original, copyPath, filepath.Join(private, copyName),
		filepath.Join(root, "credentials.sync-conflict-20261204-101000-AAAAAAA.json"),
		filepath.Join(archive, "meeting.txt")} {
		putFixture(t, name, "fixture")
	}
	d.scanFileConflicts()
	files, _ := d.projectConflicts(entry.ID)
	if len(files) != 1 || !files.ContainsPair(original, copyPath) {
		t.Fatalf("unexpected reviewable paths: %v", files)
	}
	t.Run("directory replaced after scan", func(t *testing.T) {
		if err := os.Rename(link, filepath.Join(root, "previous")); err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" {
			cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/j", "notes", "archive")
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				if linkErr := os.Symlink(archive, link); linkErr != nil {
					t.Skipf("cannot create a directory link for this test: %v %s; %v", err, out, linkErr)
				}
			}
		} else if err := os.Symlink(archive, link); err != nil {
			t.Fatal(err)
		}
		if _, err := d.OpenConflictFile(entry.ID, original, false); err == nil {
			t.Fatal("opened another directory through a cached conflict")
		}
		if _, err := d.CompareConflictFiles(entry.ID, original, copyPath); err == nil {
			t.Fatal("compared files through a replaced directory")
		}
	})
}
