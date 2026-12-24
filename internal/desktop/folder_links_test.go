package desktop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

// linkedDirectory returns a directory and a link that leads to it.
func linkedDirectory(t *testing.T) (target, link string) {
	t.Helper()
	base, err := realpath.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, link = filepath.Join(base, "Art"), filepath.Join(base, "link")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, link, target)
	return target, link
}

func TestSharedFolderBehindLink(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	target, link := linkedDirectory(t)
	entry := saveTestProject(t, d, link)
	id := entry.Project.Folders[0].ID
	ws := openFakeSession(t, d, fake, entry)
	configure := func(want ...string) {
		t.Helper()
		fake.sent()
		if err := ws.engine.configure(entry.Project); err != nil {
			t.Fatal(err)
		}
		if got := fake.sent(); !slices.Equal(got, want) {
			t.Fatalf("requests: %v", got)
		}
	}
	approve := func() error {
		folders := []map[string]any{}
		for _, folder := range fake.folders {
			folders = append(folders, folder)
		}
		config, err := json.Marshal(folders)
		if err != nil {
			t.Fatal(err)
		}
		return ws.engine.active.addPeerToFolders(syncConfigRecord{"folders": config}, "PEER")
	}

	// An earlier version stored the link itself. Its index stays valid.
	fake.folders[id] = map[string]any{"id": id, "path": link, "paused": false, "devices": []string{}}
	configure("PUT config/folders")
	if got := fake.folders[id]["path"]; got != target {
		t.Fatalf("engine uses %v", got)
	}
	if err := approve(); err != nil {
		t.Fatal("a device cannot join", err)
	}

	// The same name can lead to another directory later.
	other := filepath.Join(filepath.Dir(target), "Other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, link, other)
	configure("PATCH config/folders/"+id, "DELETE config/folders/"+id, "PUT config/folders")
	if got := fake.folders[id]["path"]; got != other {
		t.Fatalf("engine uses %v", got)
	}
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, other, target)
	if err := approve(); err == nil {
		t.Fatal("approved a device after the shared directory became a link")
	}
}

func TestEarlierLinkIsNotStale(t *testing.T) {
	d := testDesktop(t)
	target, link := linkedDirectory(t)
	entry := saveTestProject(t, d, link)
	profile, id := t.TempDir(), entry.Project.Folders[0].ID
	shared := (&syncEngine{root: d.root, ignoreTemplate: d.ignoreTemplate}).prepareSharedFolders(entry.Project.Folders, folderIdentities{}, nil)
	if shared.folders[0].Path != target {
		t.Fatal(shared)
	}
	for path, stale := range map[string]bool{link: false, target: false, filepath.Dir(target): true, filepath.Join(target, "missing"): true} {
		config := fmt.Sprintf(`<configuration><folder id="%s" path="%s"/></configuration>`, id, escapeXML(path))
		if err := os.WriteFile(filepath.Join(profile, "config.xml"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		loaded, err := readProfileConfig(profile)
		if err != nil || loaded.stale(entry.Project.ID, filepath.Join(profile, "manifest"), &shared) != stale {
			t.Errorf("%s: paused start = %t, %v", path, !stale, err)
		}
	}
}

func TestConflictsBelowLink(t *testing.T) {
	d := testDesktop(t)
	target, link := linkedDirectory(t)
	folder := filepath.Join(link, "notes")
	original := filepath.Join(folder, "plan.txt")
	copyPath := filepath.Join(folder, "plan.sync-conflict-20261204-101000-AAAAAAA.txt")
	if err := os.Mkdir(filepath.Join(target, "notes"), 0700); err != nil {
		t.Fatal(err)
	}
	putFixture(t, original, "ours")
	putFixture(t, copyPath, "theirs")
	entry := saveTestProject(t, d, folder)
	d.scanFileConflicts()
	if files, _ := d.projectConflicts(entry.ID); !files.ContainsPair(original, copyPath) {
		t.Fatalf("conflicts: %v", files)
	}
	if result, err := d.CompareConflictFiles(entry.ID, original, copyPath); err != nil || result.Mode != "diff" {
		t.Fatal(result, err)
	}
}
