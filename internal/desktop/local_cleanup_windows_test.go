package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func TestLocalDisconnectAndCleanupScope(t *testing.T) {
	d := &Desktop{library: t.TempDir(), joinRoot: t.TempDir(), root: t.TempDir()}
	linked := t.TempDir()
	entry, err := d.registry().PrepareHostProject(projects.DefaultSpaceID, "Managed", []string{linked}, []string{"Files"})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	copy, err := d.ProjectLocalCopy(entry.ID)
	if err != nil || copy.Path != filepath.Dir(entry.Project.Folders[1].Path) || copy.Identity == "" {
		t.Fatal(copy, err)
	}
	source := filepath.Join(linked, "original.txt")
	file := filepath.Join(entry.Project.Folders[1].Path, "notes.txt")
	for _, path := range []string{source, file} {
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.RecycleLocalCopy(copy); !errors.Is(err, errCopyActive) {
		t.Fatalf("active registration allowed: %v", err)
	}
	if err = d.RemoveProject(entry.ID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{source, file} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{d.joinRoot, filepath.Dir(copy.Path), linked} {
		if _, err := d.previewDetachedCopy(path); err == nil {
			t.Fatalf("offered %s", path)
		}
	}
	restarted := &Desktop{library: d.library, root: d.root, joinRoot: d.joinRoot}
	if got, err := restarted.previewDetachedCopy(copy.Path); got != copy || err != nil {
		t.Fatal(got, err)
	}
	other, err := d.registry().PrepareHostProject(projects.DefaultSpaceID, "Other", []string{filepath.Dir(file)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.registry().Save(other); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.RecycleLocalCopy(copy); !errors.Is(err, errCopyActive) {
		t.Fatalf("reassigned project allowed: %v", err)
	}
	if err = d.RemoveProject(other.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(copy.Path, copy.Path+"-saved"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(copy.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.RecycleLocalCopy(copy); !errors.Is(err, errCopyChanged) {
		t.Fatalf("replacement allowed: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal(err)
	}
}

func TestLocalCopyBelowLinkedHome(t *testing.T) {
	target, home := linkedDirectory(t)
	d := &Desktop{library: t.TempDir(), joinRoot: filepath.Join(home, "Syncworking"), root: t.TempDir()}
	entry, err := d.registry().PrepareHostProject(projects.DefaultSpaceID, "Managed", nil, []string{"Files"})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	stored := filepath.Join(target, "Syncworking", "Default", "Managed")
	copy, err := d.ProjectLocalCopy(entry.ID)
	if err != nil || copy.Path != stored {
		t.Fatal(copy, err)
	}
	if err = d.RemoveProject(entry.ID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{stored, filepath.Join(d.joinRoot, "Default", "Managed")} {
		if got, err := d.previewDetachedCopy(path); got != copy || err != nil {
			t.Fatal(got, err)
		}
	}
	testlink.Directory(t, filepath.Join(d.joinRoot, "Default", "Alias"), stored)
	if _, err := d.previewDetachedCopy(filepath.Join(d.joinRoot, "Default", "Alias")); err == nil {
		t.Fatal("offered a link")
	}
}

func TestLegacyLocalCopyAndOtherRunningEngine(t *testing.T) {
	d := &Desktop{library: t.TempDir(), joinRoot: t.TempDir(), root: t.TempDir()}
	profile := filepath.Join(d.root, strings.Repeat("b", 64))
	path := filepath.Join(d.joinRoot, "Default", "Previous")
	child := filepath.Join(path, "Shared")
	for _, p := range []string{profile, child} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	contents := fmt.Sprintf(`<configuration><folder id="%s-01" path="%s"/></configuration>`, strings.Repeat("a", 32), child)
	if err := os.WriteFile(filepath.Join(profile, "config.xml"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := d.previewDetachedCopy(path); err != nil || got.Path != path {
		t.Fatal(got, err)
	}
	log, err := os.OpenFile(filepath.Join(profile, "launcher.log"), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	if _, err := d.previewDetachedCopy(path); !errors.Is(err, errCopyActive) {
		t.Fatalf("live profile allowed: %v", err)
	}
	if err = log.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(path, "unrelated.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.previewDetachedCopy(path); err == nil {
		t.Fatal("offered unrecognized contents of legacy container")
	}
}
