package desktop

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func engineFixture(program string) fstest.MapFS {
	bundle := fstest.MapFS{"SHA256SUM": {Data: fmt.Appendf(nil, "%x\n", sha256.Sum256([]byte(program)))}, "syncthing.exe": {Data: []byte(program)}}
	for _, name := range []string{"LICENSE.txt", "AUTHORS.txt", "README.txt", "SOURCE.txt"} {
		bundle[name] = &fstest.MapFile{Data: []byte(name + " of the " + program)}
	}
	return bundle
}

func TestEngineKeepsItsPathAcrossUpdates(t *testing.T) {
	for name, installed := range map[string]bool{"installed": true, "portable": false} {
		t.Run(name, func(t *testing.T) {
			installation, local := t.TempDir(), t.TempDir()
			want := filepath.Join(local, "engine", "syncthing.exe")
			if installed {
				folder := filepath.Join(installation, "syncthing")
				if err := os.Mkdir(folder, 0700); err != nil {
					t.Fatal(err)
				}
				putFixture(t, filepath.Join(folder, "SOURCE.txt"), "the installed engine")
				want = filepath.Join(folder, "syncthing.exe")
			}
			for _, program := range []string{"first engine", "second engine"} {
				bundle := engineFixture(program)
				for range 2 {
					path, err := prepareEngine(bundle, installation, local)
					if err != nil || path != want {
						t.Fatalf("%s runs from %s: %v", program, path, err)
					}
					for file, source := range bundle {
						data, err := os.ReadFile(filepath.Join(filepath.Dir(path), file))
						if file != "SHA256SUM" && (err != nil || string(data) != string(source.Data)) {
							t.Fatalf("%s holds %q: %v", file, data, err)
						}
					}
					putFixture(t, path, "damaged")
				}
			}
			if _, err := os.Stat(filepath.Join(local, "engine")); installed && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("unpacked a second engine", err)
			}
		})
	}
}

func TestEngineFallsBackBesideTheInstallation(t *testing.T) {
	bundle := engineFixture("engine")
	installation, local := t.TempDir(), t.TempDir()
	folder, spare := filepath.Join(installation, "syncthing"), filepath.Join(local, "engine", "syncthing.exe")
	program := filepath.Join(folder, "syncthing.exe")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	prepared := func(want string) {
		t.Helper()
		if path, err := prepareEngine(bundle, installation, local); err != nil || path != want {
			t.Fatalf("engine at %s, want %s: %v", path, want, err)
		}
	}
	putFixture(t, program, "someone's own Syncthing")
	prepared(spare)
	if data, err := os.ReadFile(program); err != nil || string(data) != "someone's own Syncthing" {
		t.Fatalf("replaced a program of the user: %q, %v", data, err)
	}
	// A folder in its place cannot be replaced, like a program that still runs.
	putFixture(t, filepath.Join(folder, "SOURCE.txt"), "the installed engine")
	if err := errors.Join(os.Remove(program), os.Mkdir(program, 0700)); err != nil {
		t.Fatal(err)
	}
	prepared(spare)
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	prepared(program)

	bundle["syncthing.exe"].Data = []byte("another program")
	if err := errors.Join(os.Remove(program), os.Remove(spare)); err != nil {
		t.Fatal(err)
	}
	if path, err := prepareEngine(bundle, installation, local); err == nil {
		t.Fatal("ran a program that does not match its checksum", path)
	}
	for _, path := range []string{program, spare} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("wrote an unverified program to", path)
		}
	}
}
