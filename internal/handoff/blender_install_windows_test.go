package handoff

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledBlenderOffer(t *testing.T) {
	state, programs := t.TempDir(), t.TempDir()
	t.Setenv("ProgramFiles", programs)
	t.Setenv("ProgramW6432", "")
	a := testPeer(t, "receiver")
	a.folderID = strings.Repeat("a", 32) + "-01"
	if offers, _, err := LoadPrograms(state, a.folderID, nil); err != nil || len(offers) != 1 || offers[0].Kind != "compute.wasi" {
		t.Fatal("absent Blender", offers, err)
	}
	install := func(version string) string {
		t.Helper()
		dir := filepath.Join(programs, "Blender Foundation", "Blender "+version)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(dir, "blender.exe")
		if err := os.WriteFile(exe, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		return exe
	}
	install("4.9")
	recent := install("4.10")
	install("9.0 backup")
	offers, _, err := LoadPrograms(state, a.folderID, []string{a.root})
	if err != nil || len(offers) != 2 || offers[1].Kind != "app.blender-session" {
		t.Fatal(offers, err)
	}
	p := offers[1].Program
	if p.Executable != recent || p.Device != "CPU" || a.checkOffered(p) != nil {
		t.Fatal("automatic Blender selection", p.Executable)
	}
	if offers, _, err := LoadPrograms(state, a.folderID, []string{programs}); err != nil || len(offers) != 1 || offers[0].Kind != "compute.wasi" {
		t.Fatal("offered a shared executable", offers, err)
	}
	if offers, problems, err := LoadPrograms(state, a.folderID, []string{filepath.Join(state, "compute", "shared")}); err != nil || len(offers) != 0 || len(problems) != 1 {
		t.Fatal("accepted shared staging", offers, problems, err)
	}
	// An update removes the old files before it copies the new ones.
	if err := os.Rename(recent, recent+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(programs, "Blender Foundation", "Blender 4.9"), filepath.Join(programs, "Blender Foundation", "older")); err != nil {
		t.Fatal(err)
	}
	if err := a.checkOffered(p); err != errProgramAway {
		t.Fatal("decided during an update of Blender", err)
	}
	if err := os.Rename(recent+".old", recent); err != nil {
		t.Fatal(err)
	}
	config := writeProgramConfig(t, state, a.folderID, []Program{})
	if offers, _, err := LoadPrograms(state, a.folderID, nil); err != nil || len(offers) != 0 || !errors.Is(a.checkOffered(p), programWithdrawn) {
		t.Fatal("empty private profile did not withdraw the automatic offer", offers, err)
	}
	writeProgramConfig(t, state, a.folderID, []Program{*p})
	if offered, err := a.programOffered(p); offered || err != nil {
		t.Fatal("manual and automatic offers reused a queued job's worker identity")
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := a.checkOffered(p); err != nil {
		t.Fatal("automatic discovery did not resume", err)
	}
}
