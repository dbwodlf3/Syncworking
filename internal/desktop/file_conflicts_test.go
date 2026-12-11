package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/diff"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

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
		if err != nil {
			t.Fatal(err)
		}
		return projects.FileConflicts[project.ID]
	}
	want := []FileConflict{{Original: filepath.Join(sub, "회의.md"), Copies: []string{first, second}}}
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
	if _, err := desktop.CompareConflictFiles(project.ID, original, other); err == nil {
		t.Fatal("accepted an unrelated file for comparison")
	}
	if _, err := desktop.OpenConflictFile(project.ID, other, false); err == nil {
		t.Fatal("opened a file outside the conflict list")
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
