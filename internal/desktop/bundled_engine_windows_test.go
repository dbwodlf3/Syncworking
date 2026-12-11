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
	t.Setenv("LOCALAPPDATA", t.TempDir())
	installation := t.TempDir()
	engineDir := filepath.Join(installation, "syncthing")
	if err := os.Mkdir(engineDir, 0700); err != nil {
		t.Fatal(err)
	}
	previous := filepath.Join(engineDir, "syncthing.exe")
	putFixture(t, previous, "previous installation")
	binary, err := bundledSyncthing(installation)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(binary) || binary == previous {
		t.Fatal(binary)
	}
	version, err := exec.Command(binary, "--version").Output()
	if err != nil || !strings.Contains(string(version), "v2.1.7+syncworking2") {
		t.Fatalf("%s: %v", version, err)
	}
	putFixture(t, binary, "damaged cached image")
	if next, err := bundledSyncthing(installation); err != nil || next != binary {
		t.Fatal(next, err)
	}
	if _, err = exec.Command(binary, "--version").Output(); err != nil {
		t.Fatal(err)
	}
}
