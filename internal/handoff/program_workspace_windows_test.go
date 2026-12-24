package handoff

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// The app ended right after it had published a result. At the next attempt
// another program, such as a virus scanner, keeps the file to itself.
func TestPublishedResultCanBeHeldForAWhile(t *testing.T) {
	_, worker, service, job := sendProgramJob(t, func(*Program) {}, "fixture-write")
	unblock := blockResults(t, worker, service, job)
	if err := worker.Receive(t.Context(), "B", service, job.ID); err == nil {
		t.Fatal("published into a file")
	}
	published := filepath.Join(worker.root, filepath.FromSlash(job.OutputPaths[0]))
	if err := unblock(); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Dir(published), os.DirFS(runDirectories(t, service)[0])); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(published)
	if err != nil {
		t.Fatal(err)
	}
	const shared = 0
	holder, err := windows.CreateFile(name, windows.GENERIC_READ, shared, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Receive(t.Context(), "B", service, job.ID); err == nil || onlyRow(t, worker).Code != publishingResult.code {
		t.Error("judged a file that could not be read", err, onlyRow(t, worker))
	}
	if err := windows.CloseHandle(holder); err != nil {
		t.Fatal(err)
	}
	if err := worker.Receive(t.Context(), "B", service, job.ID); err != nil || onlyRow(t, worker).Code != programCompleted.code {
		t.Error(err, onlyRow(t, worker))
	}
}
