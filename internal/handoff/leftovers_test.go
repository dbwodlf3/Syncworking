package handoff

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOnlyWantedFilesSurviveACrash(t *testing.T) {
	_, worker, service, job := sendProgramJob(t, func(*Program) {}, "fixture-write")
	results := filepath.Join(worker.root, "handoffs")
	if err := os.WriteFile(results, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := worker.Receive(t.Context(), "B", service, job.ID); err == nil {
		t.Fatal("published into a file")
	}
	if err := os.Remove(results); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("b", 32)
	private := service.Program.directory
	unpublished := filepath.Join(private, runPrefix+job.ID)
	published, personal := filepath.Join(results, other), filepath.Join(results, "notes.local")
	leftovers := []string{filepath.Join(private, runPrefix+other), filepath.Join(private, appPrefix+"1234567890"),
		filepath.Join(results, other+stagingSuffix), filepath.Join(results, ".syncthing.OLD.tmp")}
	scripts := []string{filepath.Join(private, "run-tests"), filepath.Join(private, "app-2026"), filepath.Join(private, "tools")}
	for _, dir := range slices.Concat(leftovers, scripts, []string{published, personal}) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cleaned := func(folder *Session, left, gone []string) {
		t.Helper()
		NewProgramLoader(service.Program.state, []string{worker.root}).RemoveLeftovers(map[string]*Session{worker.folderID: folder})
		for _, dir := range left {
			if _, err := os.Stat(dir); err != nil {
				t.Fatal("removed", dir, err)
			}
		}
		for _, dir := range gone {
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("kept", dir, err)
			}
		}
	}
	lock, err := lockRunner(filepath.Join(private, appLock))
	if err != nil || lock == nil {
		t.Fatal("lock runner", err)
	}
	cleaned(worker, append(leftovers, unpublished, published), nil) // Another process works here.
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	cleaned(worker, append(scripts, unpublished, published, personal), leftovers)
	claim := filepath.Join(private, worker.folderID+"-"+job.ID+runClaimSuffix)
	if err := errors.Join(os.Rename(claim, claim+".away"), os.Mkdir(claim, 0700)); err != nil {
		t.Fatal(err)
	}
	cleaned(worker, []string{unpublished}, nil) // The receipt cannot be read now.
	if err := errors.Join(os.Remove(claim), os.Rename(claim+".away", claim)); err != nil {
		t.Fatal(err)
	}
	worker.State = "" // The PC lost power before it deleted the result as well.
	if err := worker.CancelLocal(job.ID); err != nil {
		t.Fatal(err)
	}
	cleaned(nil, []string{unpublished, published}, nil) // The folder is unavailable, so nobody knows.
	cleaned(worker, []string{published}, []string{unpublished})
}
