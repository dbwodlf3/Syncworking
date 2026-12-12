package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestReceiverDeclinesDelayedJobAfterProfileChange(t *testing.T) {
	ctx := t.Context()
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	entry := registerAgentProject(t, d, "Queue")
	folder := entry.Project.Folders[0]
	dir := d.projectManifestDir(entry)
	catalog := handoff.OpenCatalog(dir, folder.ID)
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "compute"), 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(state, "compute", folder.ID+".local.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	configure := func(description string) {
		t.Helper()
		program := handoff.Program{Name: "export", Description: description, Executable: exe,
			ProgramFiles: handoff.ProgramFiles{Outputs: []string{"result.txt"}}}
		if err := atomicfile.WriteJSON(config, []handoff.Program{program}); err != nil {
			t.Fatal(err)
		}
	}
	collect := func() []incomingWork {
		t.Helper()
		// Each pass uses a new receiver, including after the profile change.
		r := folderReceiver{desktop: d, state: state, secret: "receiver"}
		work, err := r.collect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return work
	}
	configure("First version")
	collect()
	workers, err := catalog.WorkerOffers(ctx, handoff.WorkerFilter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var worker string
	for _, w := range workers.Workers {
		if w.Service == "compute.export" && w.Local {
			worker = w.ID
		}
	}
	owner, err := manifest.LocalWriterID(dir)
	if err != nil || owner == "" || worker == "" {
		t.Fatal("missing local worker", err)
	}
	configure("Replacement profile")
	collect()
	// The old request arrives after the replacement ID has been advertised.
	id := strings.Repeat("c", 32)
	request := handoff.Job{ID: id, WorkerID: worker, Service: "compute.export", CreatedAt: time.Now().UTC(),
		OutputPaths: []string{"handoffs/" + id + "/result.txt"}}
	record := map[string]any{"owner": strings.Repeat("b", 24), "target": owner, "value": request}
	if err := manifest.Write(filepath.Join(dir, "request-"+folder.ID+"."+id+".json"), record); err != nil {
		t.Fatal(err)
	}
	work := collect()
	if len(work) != 1 || work[0].lane != checkLane {
		t.Fatalf("expected one pending decline: %+v", work)
	}
	configure("First version")
	if err := work[0].run(ctx); err != nil {
		t.Fatal(err)
	}
	if jobs := collect(); len(jobs) != 1 || jobs[0].lane != programLane {
		t.Fatal("restoring the profile should keep the original request queued")
	}
	configure("Replacement profile")
	work = collect()
	if len(work) != 1 || work[0].lane != checkLane {
		t.Fatalf("missing decline after replacement: %+v", work)
	}
	if err := work[0].run(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := catalog.List(ctx, handoff.Filter{})
	if err != nil || len(jobs.Handoffs) != 1 || jobs.Handoffs[0].Status != "declined" || len(collect()) != 0 {
		t.Fatal("queued request did not reach a terminal state", jobs, err)
	}
	workers, err = catalog.WorkerOffers(ctx, handoff.WorkerFilter{}, nil)
	if err != nil || len(workers.Workers) == 0 {
		t.Fatal("missing worker offers", err)
	}
	for _, w := range workers.Workers {
		if w.PendingJobs != 0 {
			t.Fatal("the withdrawn profile still blocks the receiving device")
		}
	}
}
