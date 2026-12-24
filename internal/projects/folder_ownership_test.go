package projects

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func TestProjectFolderOwnership(t *testing.T) {
	s := Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	subject := makeSpaceTestEntry("a", DefaultSpaceID, "First")
	root := filepath.Join(t.TempDir(), "source")
	child := filepath.Join(root, "content")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	subject.Project.Folders = []Folder{{ID: subject.ID + "-01", Name: "content", Path: root}}
	subject.StorageDirectory = filepath.Join("Default", "First")
	checkout := t.TempDir()
	subject.GitFolders = map[string]gitrepo.Binding{subject.ID + "-01": {Path: checkout}}
	if err := s.Save(subject); err != nil {
		t.Fatal(err)
	}
	second, err := s.SaveSpace("", "Other space")
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "link")
	testlink.Directory(t, alias, root)
	paths := []string{root, child, filepath.Dir(root), filepath.Join(child, "planned"), checkout,
		filepath.Join(s.FolderRoot, subject.StorageDirectory, "unused"), alias, filepath.Join(alias, "content"), filepath.Join(alias, "planned")}
	for _, path := range paths {
		for _, space := range []string{DefaultSpaceID, second.ID} {
			if _, err := s.PrepareHostProject(space, "Second", []string{path}, nil); !errors.Is(err, ErrFolderOwned) {
				t.Fatalf("accepted overlapping path %q: %v", path, err)
			}
		}
	}
	sibling := filepath.Join(filepath.Dir(root), "source-backup")
	if _, err := s.PrepareHostProject(DefaultSpaceID, "Second", []string{sibling}, nil); err != nil {
		t.Fatal("independent sibling rejected", err)
	}
}

func TestOnePassLooksUpEachFolderOnce(t *testing.T) {
	base := t.TempDir()
	path := func(name string) string { return filepath.Join(base, name) }
	for _, name := range []string{"used", "free"} {
		if err := os.Mkdir(path(name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	testlink.Directory(t, path("link"), path("used"))
	first, second := makeSpaceTestEntry("a", DefaultSpaceID, "First"), makeSpaceTestEntry("b", DefaultSpaceID, "Second")
	first.Project.Folders = []Folder{{ID: first.ID + "-01", Name: "used", Path: path("used")}}
	second.Project.Folders = []Folder{{ID: second.ID + "-01", Name: "link", Path: path("link")}}
	catalog, s := Catalog{Projects: []Entry{first, second}}, Store{}
	pass := s.ResolvingOnce()
	for _, entry := range catalog.Projects {
		if err := pass.FolderOwnership(catalog, entry); !errors.Is(err, ErrFolderOwned) {
			t.Fatal("two projects share one directory", err)
		}
	}
	if err := os.Remove(path("link")); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, path("link"), path("free"))
	if err := pass.FolderOwnership(catalog, second); !errors.Is(err, ErrFolderOwned) {
		t.Error("looked up a folder again during one pass", err)
	}
	for _, next := range []Store{s, s.ResolvingOnce()} {
		if err := next.FolderOwnership(catalog, second); err != nil {
			t.Error("kept a location beyond its pass", err)
		}
	}
}
