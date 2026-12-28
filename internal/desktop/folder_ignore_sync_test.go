package desktop

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

func TestTildeDirectorySync(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING to a Syncthing 2.x executable")
	}
	host, guest := testSyncthingPeers(t)
	for _, app := range []*App{host, guest} {
		app.engine.ignoreTemplate = legacyIgnoreTemplate
	}
	source := t.TempDir()
	const pkg = "Project/Packages/com.example.tools/"
	shared := []string{
		pkg + "Dependencies~/lib/runtime.dll", pkg + "Dependencies~/lib/runtime.dll.meta",
		pkg + "Samples~/scene.txt", pkg + "Documentation~/guide.md",
	}
	ignored := []string{
		pkg + "notes.txt~", pkg + "Dependencies~/lib/.env", pkg + "Dependencies~/lib/signing.key~",
		pkg + "Samples~/.git/config", pkg + "Samples~/project-only.txt",
		pkg + "Samples~/.npmrc", pkg + "Samples~/.pypirc~", pkg + "Samples~/.kube/config",
		pkg + "Samples~/.docker/config.json", pkg + "Samples~/auth.ppk", pkg + "Samples~/settings.local.toml",
		pkg + "Samples~/Server.PEM",
	}
	write := func(root, name, value string) {
		t.Helper()
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(source, ".stignore", legacyIgnoreTemplate+"\nproject-only.txt\n!.env\n!*.key~\n!.git\n!keep.tmp\n")
	write(source, pkg+"package.json", "{}")
	for _, name := range shared {
		write(source, name, "first version")
	}
	for _, name := range ignored {
		write(source, name, "local fixture")
	}
	write(source, "keep.tmp", "project exception")
	state, err := createSessionProject(host, "Package files", []string{source}, binary)
	if err != nil {
		t.Fatal(err)
	}
	invitation, err := host.CreateCode("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := joinSessionProject(guest, invitation.Code, binary)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.DecideGuest(waiting.WaitingID, true); err != nil {
		t.Fatal(err)
	}
	joined, err := guest.CheckJoin()
	if err != nil || joined.Entry == nil {
		t.Fatalf("guest could not join: %v", err)
	}
	received := joined.Entry.Project.Folders[0].Path
	waitFor := func(root, name, want string) {
		t.Helper()
		for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); {
			// This way of reading lets the engine replace the file meanwhile.
			if data, err := atomicfile.ReadRegular(filepath.Join(root, filepath.FromSlash(name)), 1<<20); err == nil && string(data) == want {
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("missing synced content for %s", name)
	}
	// The manifest arrives with the old rules while the tilde directories
	// are still absent from the sender's index.
	waitFor(received, pkg+"package.json", "{}")
	fileURL := "db/file?folder=" + state.Entry.Project.Folders[0].ID + "&file="
	if err := host.engine.active.api(http.MethodGet, fileURL+url.QueryEscape(shared[0]), nil, nil); err == nil || !strings.Contains(err.Error(), "Syncthing API 404:") {
		t.Fatalf("old defaults did not exclude the package dependency: %v", err)
	}
	guest.Stop()
	host.Stop()
	// On Linux the old rules match only names in lower case.
	const capitalized = "Secrets/token.txt"
	write(source, capitalized, "local fixture")
	ignored = append(ignored, capitalized)
	// Both PCs generate results locally and only publish selected files.
	for _, name := range []string{"builds/app.zip", "qa-results/frame.png", "handoffs/run/debug.log"} {
		write(source, name, "local result")
		ignored = append(ignored, name)
	}
	write(source, "tests/fixtures/dist/app.js", "fixture")
	write(source, "handoffs/run/frame.png", "selected frame")
	const report = "test-results/report.xml"
	write(received, report, "local report")
	write(received, "handoffs/run/"+report, "selected report")
	host.engine.ignoreTemplate = ignoreTemplateFor("linux", testIgnoreTemplate(t))
	guest.engine.ignoreTemplate = testIgnoreTemplate(t)
	if _, err := host.OpenProject(state.Entry.ID, binary); err != nil {
		t.Fatal(err)
	}
	if _, err := guest.OpenProject(joined.Entry.ID, binary); err != nil {
		t.Fatal(err)
	}
	for _, name := range shared {
		waitFor(received, name, "first version")
	}
	waitFor(received, "tests/fixtures/dist/app.js", "fixture")
	waitFor(received, "handoffs/run/frame.png", "selected frame")
	waitFor(source, "handoffs/run/"+report, "selected report")
	if err := guest.engine.active.api(http.MethodGet, fileURL+report, nil, nil); err == nil || !strings.Contains(err.Error(), "Syncthing API 404:") {
		t.Fatalf("expected the local test report to be absent from the guest index: %v", err)
	}
	if err := host.engine.active.api(http.MethodGet, fileURL+"keep.tmp", nil, nil); err != nil {
		t.Fatalf("project exception was ignored: %v", err)
	}
	for _, name := range ignored {
		err := host.engine.active.api(http.MethodGet, fileURL+url.QueryEscape(name), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "Syncthing API 404:") {
			t.Fatalf("expected %s to be absent from the sender index: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(received, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Fatalf("unexpected receiver file %s: %v", name, err)
		}
	}
	write(received, shared[0], "updated on receiver")
	waitFor(source, shared[0], "updated on receiver")
	const added, lock = pkg + "Additional.Data~/new.txt", "~$plan.xlsx"
	write(received, lock, "open in another program")
	write(received, added, "added after upgrade")
	waitFor(source, added, "added after upgrade")
	if _, err := os.Stat(filepath.Join(source, lock)); !os.IsNotExist(err) {
		t.Fatal("shared the lock file of an open document", err)
	}
}
