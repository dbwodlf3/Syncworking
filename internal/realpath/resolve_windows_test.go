package realpath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func TestOnDriveLeavesOtherServersAlone(t *testing.T) {
	for path, want := range map[string]bool{
		`C:\Tools\app.exe`: true, "c:/Tools/app.exe": true, `\\?\C:\Tools\app.exe`: true,
		`\\SERVER_NAME\share\app.exe`: false, "//SERVER_NAME/share/app.exe": false, `\\?\UNC\SERVER_NAME\share\app.exe`: false,
		`\\.\pipe\app`: false, `\\`: false, `\Tools\app.exe`: false, "app.exe": false,
	} {
		if OnDrive(path) != want {
			t.Errorf("OnDrive(%q) = %t", path, !want)
		}
	}
}

func TestResolveFollowsJunctions(t *testing.T) {
	base, err := Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, link := filepath.Join(base, "Shared Art"), filepath.Join(base, "link")
	file := filepath.Join(target, "Scenes", "Main.txt")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, link, target)
	for name, want := range map[string]string{
		link:                                   target,
		link + `\`:                             target,
		filepath.Join(link, "scenes"):          filepath.Dir(file),
		filepath.Join(link, `SCENES\main.TXT`): file,
		filepath.Join(base, "shared ART"):      target,
	} {
		if resolved, err := Resolve(name); err != nil || resolved != want {
			t.Errorf("Resolve(%q) = %q, %v", name, resolved, err)
		}
		if kept, err := ResolveKeepingDrive(name); err != nil || kept != want {
			t.Errorf("ResolveKeepingDrive(%q) = %q, %v", name, kept, err)
		}
	}
	if !Same(link, target) || Same(link, base) || Same(link, filepath.Join(base, "missing")) {
		t.Error("two names of one directory were not matched")
	}

	gone := filepath.Join(base, "gone")
	if err := os.Mkdir(gone, 0700); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, filepath.Join(base, "dangling"), gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"missing", "dangling", `dangling\file`, `missing\file`} {
		if _, err := Resolve(filepath.Join(base, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Resolve(%q): %v", name, err)
		}
	}
	if _, err := Resolve("."); err == nil {
		t.Error("resolved a relative path")
	}
}
