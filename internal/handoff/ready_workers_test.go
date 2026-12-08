package handoff

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

func TestReadyRemoteWorkersAtDiscoveryAndDispatch(t *testing.T) {
	ctx := t.Context()
	a, b := testPeer(t, "editor"), testPeer(t, "renderer")
	a.LocalDeviceID = func() string { return "editor" }
	b.LocalDeviceID = func() string { return "renderer" }
	connected := true
	a.ConnectedDevices = func() (map[string]bool, error) { return map[string]bool{"renderer": connected}, nil }
	pct, mib := 65, uint64(4096)
	p := LocalService{Name: "verify", Kind: Verify, Capabilities: "Check files", Resources: &hostload.Snapshot{
		SampledAt: time.Now().UTC(), CPUIdlePercent: &pct, AvailableMemoryMiB: &mib,
	}}
	if _, err := a.OfferLocal("a", p); err != nil {
		t.Fatal(err)
	}
	offer := func(p LocalService) Worker {
		t.Helper()
		w, err := b.OfferLocal("b", p)
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, b, a, "worker", w.ID)
		return w
	}
	worker := offer(p)
	minimums := &ResourceMinimums{CPUIdlePercent: 50, AvailableMemoryMiB: 2048}
	filter := WorkerFilter{MinResources: minimums}
	discover := func(want ...string) {
		t.Helper()
		list, err := a.ListWorkers(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, w := range list.Workers {
			if w.Local || w.DeviceID != "renderer" || w.PendingJobs != 0 {
				t.Fatal("ineligible candidate", w)
			}
			ids = append(ids, w.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("ready workers: got %v, want %v", ids, want)
		}
	}
	discover(worker.ID)
	minimums.AvailableMemoryMiB = mib + 1
	discover()
	minimums.AvailableMemoryMiB = mib
	minimums.CPUIdlePercent = pct + 1
	discover()
	minimums.CPUIdlePercent = pct
	connected = false
	discover()
	connected = true
	writeInput(t, a, "notes.txt", []byte("ready"))
	in := Request{RequestKey: strings.Repeat("1", 32), Agent: "Editor", Title: "Verify notes", Instructions: "Verify input", Requirements: "SHA-256",
		Service: Verify, WorkerID: worker.ID, InputPaths: []string{"notes.txt"}, MinResources: minimums}
	p.Busy = true
	offer(p)
	discover()
	if _, err := a.Request(ctx, in); err == nil {
		t.Fatal("dispatched to a worker that became busy after discovery")
	}
	p.Busy = false
	offer(p)
	discover(worker.ID)
	checks := 0
	a.ConnectedDevices = func() (map[string]bool, error) {
		checks++
		return map[string]bool{"renderer": checks == 1}, nil
	}
	if _, err := a.Request(ctx, in); err == nil {
		t.Fatal("dispatched after the worker disconnected during input preparation")
	}
	a.ConnectedDevices = func() (map[string]bool, error) { return map[string]bool{"renderer": connected}, nil }
	job, err := a.Request(ctx, in)
	if err != nil || job.WorkerID != worker.ID {
		t.Fatal(job, err)
	}
	other := p
	other.Name, other.Kind = "another service", Review
	offer(other)
	discover() // Both offers share the receiving PC and its unfinished request.
	in.RequestKey = strings.Repeat("2", 32)
	if _, err := a.Request(ctx, in); err == nil {
		t.Fatal("a second fresh request ignored a pending assignment")
	}
	connected = false
	in.RequestKey = strings.Repeat("1", 32)
	if retry, err := a.Request(ctx, in); err != nil || retry.ID != job.ID {
		t.Fatal("lost the original job on an offline retry", retry, err)
	}
}

func TestReadyOffersRequireCurrentEvidence(t *testing.T) {
	now := time.Now().UTC()
	links := map[string]bool{"peer": true}
	worker := Worker{DeviceID: "peer", Available: true, UpdatedAt: now}
	if !worker.ready(now, 0, links, nil) {
		t.Fatal("fresh manual offer excluded")
	}
	worker.Service = Verify
	if worker.ready(now, 0, links, nil) {
		t.Fatal("older automatic offer treated as an idle slot")
	}
	worker.ExecutionSlot = "idle"
	need := &ResourceMinimums{AvailableMemoryMiB: 1}
	if worker.ready(now, 0, links, need) {
		t.Fatal("unknown memory satisfied a minimum")
	}
	mib := uint64(128)
	worker.Resources = &hostload.Snapshot{SampledAt: now.Add(-2 * offerLifetime), AvailableMemoryMiB: &mib}
	if worker.ready(now, 0, links, need) {
		t.Fatal("expired memory measurement satisfied a minimum")
	}
	worker.UpdatedAt = now.Add(-2 * offerLifetime)
	if worker.ready(now, 0, links, nil) {
		t.Fatal("expired offer was considered ready")
	}
}

func TestDiscoveryWithoutRemoteAI(t *testing.T) {
	a, b := testPeer(t, "requester"), testPeer(t, "peer")
	b.LocalDeviceID = func() string { return "peer" }
	a.ConnectedDevices = func() (map[string]bool, error) { return map[string]bool{"peer": true}, nil }
	for _, service := range []string{Verify, Review, "", "app.render", "compute.export"} {
		p := LocalService{Name: "test", Kind: service, Capabilities: "test service"}
		if isAppService(service) || isProgramService(service) {
			p.Program = &Program{identity: service, ProgramFiles: ProgramFiles{Outputs: []string{"result.txt"}}}
			if isAppService(service) {
				p.Program.Adapter = "blender"
			}
		}
		w, err := b.OfferLocal("private", p)
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, b, a, "worker", w.ID)
	}
	list, err := a.ListWorkers(t.Context(), WorkerFilter{ReadyRemoteOnly: true, NoRemoteAI: true})
	if err != nil {
		t.Fatal(err)
	}
	var services []string
	for _, w := range list.Workers {
		services = append(services, w.Service)
	}
	slices.Sort(services)
	if !slices.Equal(services, []string{"app.render", "compute.export", Verify}) {
		t.Fatalf("services offered without another AI: %v", services)
	}
}
