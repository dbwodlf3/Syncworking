package handoff

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestWithdrawnProgramChecksLocalIdentityAndRevision(t *testing.T) {
	_, receiver, service, _, id := openTestApp(t)
	receiver.SharedPaths = func() ([]string, error) { return []string{receiver.root}, nil }
	state := service.Program.state
	config := writeProgramConfig(t, state, receiver.folderID, nil)
	ctx := t.Context()
	pending := func() Summary {
		t.Helper()
		list, err := receiver.List(ctx, Filter{LocalOnly: true})
		if err != nil || len(list.Handoffs) != 1 {
			t.Fatal(list, err)
		}
		return list.Handoffs[0]
	}
	job := pending()
	if run, err := receiver.PlanWithdrawals("another receiver", state)(job); err != nil || run != nil {
		t.Fatal("accepted another installation's worker", err)
	}
	plan := receiver.PlanWithdrawals("B", state)
	for _, alter := range []func(*Summary){
		func(j *Summary) { j.LocalWorker = false },
		func(j *Summary) { j.LocalRequester = true },
		func(j *Summary) { j.Service = "compute.other" },
		func(j *Summary) { j.Service = "" },
		func(j *Summary) { j.WorkerID = strings.Repeat("1", 32) },
		func(j *Summary) { j.Status = "working" },
		func(j *Summary) { j.Status = "completed" },
	} {
		other := job
		alter(&other)
		if run, err := plan(other); err != nil || run != nil {
			t.Fatal("planned a decline for an unrelated job", other, err)
		}
	}
	run, err := plan(job)
	if err != nil || run == nil {
		t.Fatal("expected a queued decline", err)
	}
	if err := os.WriteFile(config, []byte("["), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx); err == nil || pending().Status != "requested" {
		t.Fatal("an incomplete profile edit must not cancel the queue")
	}
	writeProgramConfig(t, state, receiver.folderID, nil)
	key := service.key(receiver.folderID, "B")
	if _, err := receiver.Report(ctx, Progress{ID: id, WorkerKey: key, Status: "issue", Note: waitingInputs}); err != nil {
		t.Fatal(err)
	}
	_ = run(ctx)
	if pending().Status != "issue" {
		t.Fatal("stale decline replaced a newer report")
	}
	run, err = plan(pending())
	if err != nil || run == nil {
		t.Fatal("missing decline for a withdrawn app awaiting input", err)
	}
	if err := run(ctx); err != nil || pending().Status != "declined" {
		t.Fatal("could not decline withdrawn app", err)
	}
}

func TestProgramHistoryKeepsBoundedDistinctIdentities(t *testing.T) {
	s := testPeer(t, "receiver")
	entries := make([]programIdentity, programHistoryLimit)
	for i := range entries {
		entries[i] = programIdentity{"compute.test", fmt.Sprintf("%064x", i)}
	}
	if err := atomicfile.WriteJSON(s.programHistoryPath(), entries); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.rememberProgram("app.test", "new"); err != nil {
			t.Fatal(err)
		}
	}
	var saved []programIdentity
	if _, err := manifest.Read(s.programHistoryPath(), &saved); err != nil || len(saved) != programHistoryLimit ||
		!slices.Equal(saved[:len(saved)-1], entries[1:]) || saved[len(saved)-1] != (programIdentity{"app.test", "new"}) {
		t.Fatal("unexpected profile history", len(saved), err)
	}
}

func TestProgramHistoryDamageDoesNotBlockCurrentOffers(t *testing.T) {
	s := testPeer(t, "receiver")
	if err := os.WriteFile(s.programHistoryPath(), []byte("["), 0600); err != nil {
		t.Fatal(err)
	}
	p := testProgram(t)
	service := LocalService{Name: p.Name, Kind: "compute." + p.Name, Capabilities: p.Description, Program: &p}
	if offer, err := s.OfferLocal("receiver", service); err != nil || !offer.Available {
		t.Fatal("damaged history prevented a valid offer", err)
	}
}

func TestWithdrawalPlannerLoadsOnceAndRechecksWriter(t *testing.T) {
	_, receiver, service, _, id := openTestApp(t)
	receiver.SharedPaths = func() ([]string, error) { return []string{receiver.root}, nil }
	state := service.Program.state
	writeProgramConfig(t, state, receiver.folderID, nil)
	list, err := receiver.List(t.Context(), Filter{LocalOnly: true})
	if err != nil || len(list.Handoffs) != 1 {
		t.Fatal(list, err)
	}
	job := list.Handoffs[0]
	plan := receiver.PlanWithdrawals("B", state)
	if run, err := plan(job); err != nil || run == nil {
		t.Fatal("missing initial withdrawal", err)
	}
	if err := atomicfile.WriteJSON(receiver.programHistoryPath(), []programIdentity{}); err != nil {
		t.Fatal(err)
	}
	run, err := plan(job)
	if err != nil || run == nil {
		t.Fatal("the same pass reloaded its private history", err)
	}
	next := receiver.PlanWithdrawals("B", state)
	if later, err := next(job); err != nil || later != nil {
		t.Fatal("a new pass reused stale profile history", err)
	}
	writer := filepath.Join(filepath.Dir(receiver.directory), "task-writer.json")
	if err := atomicfile.WriteJSON(writer, strings.Repeat("a", 24)); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if detail, err := receiver.detail(id); err != nil || detail.Report.Status != "requested" {
		t.Fatal("a prior writer's queued request was declined", err)
	}
}

// Forgotten requests can arrive in a batch and remain in every later poll.
func BenchmarkWithdrawnProgramLookup(b *testing.B) {
	state := b.TempDir()
	s := &Session{
		Catalog:     OpenCatalog(filepath.Join(state, "manifest"), strings.Repeat("a", 32)+"-01"),
		SharedPaths: func() ([]string, error) { return nil, nil },
	}
	history := make([]programIdentity, programHistoryLimit)
	for i := range history {
		history[i] = programIdentity{"compute.test", fmt.Sprintf("%064x", i)}
	}
	if err := atomicfile.WriteJSON(s.programHistoryPath(), history); err != nil {
		b.Fatal(err)
	}
	jobs := make([]Summary, 64)
	for i := range jobs {
		jobs[i] = Summary{LocalWorker: true, WorkerID: fmt.Sprintf("%032x", i), Service: "compute.test", Status: "requested"}
	}
	for b.Loop() {
		plan := s.PlanWithdrawals("receiver", state)
		for _, job := range jobs {
			if run, err := plan(job); err != nil || run != nil {
				b.Fatal("unexpected withdrawal", err)
			}
		}
	}
}
