//go:build windows && bundledengine

package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneUpdateSuppliesScannedEngine(t *testing.T) {
	local, installation := t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	engineDir, oldCache := filepath.Join(installation, "syncthing"), filepath.Join(local, "Syncworking", "engines")
	for _, directory := range []string{engineDir, filepath.Join(oldCache, "digest")} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	installed := filepath.Join(engineDir, "syncthing.exe")
	putFixture(t, installed, "previous installation")
	putFixture(t, filepath.Join(engineDir, "SOURCE.txt"), "previous installation")
	binary, err := bundledSyncthing(installation)
	if err != nil || binary != installed {
		t.Fatal(binary, err)
	}
	if _, err := os.Stat(oldCache); !os.IsNotExist(err) {
		t.Fatal("left the engines of earlier versions behind", err)
	}
	version, err := exec.Command(binary, "--version").Output()
	if err != nil || !strings.Contains(string(version), "v2.1.7+syncworking2") {
		t.Fatalf("%s: %v", version, err)
	}
	putFixture(t, binary, "damaged image")
	if next, err := bundledSyncthing(installation); err != nil || next != binary {
		t.Fatal(next, err)
	}
	if _, err = exec.Command(binary, "--version").Output(); err != nil {
		t.Fatal(err)
	}
}
