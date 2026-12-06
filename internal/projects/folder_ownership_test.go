package projects

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/gitrepo"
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
	paths := []string{root, child, filepath.Dir(root), filepath.Join(child, "planned"), checkout,
		filepath.Join(s.FolderRoot, subject.StorageDirectory, "unused")}
	alias := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, alias); err == nil {
		paths = append(paths, alias, filepath.Join(alias, "planned"))
	}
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
