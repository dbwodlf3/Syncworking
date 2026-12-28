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
	if !worker.ready(0, links, nil) {
		t.Fatal("fresh manual offer excluded")
	}
	worker.Service = Verify
	if worker.ready(0, links, nil) {
		t.Fatal("older automatic offer treated as an idle slot")
	}
	worker.ExecutionSlot = "idle"
	need := &ResourceMinimums{AvailableMemoryMiB: 1}
	if worker.ready(0, links, need) {
		t.Fatal("unknown memory satisfied a minimum")
	}
	mib := uint64(128)
	worker.Resources = &hostload.Snapshot{SampledAt: now.Add(-2 * offerLifetime), AvailableMemoryMiB: &mib}
	if worker.ready(0, links, need) {
		t.Fatal("expired memory measurement satisfied a minimum")
	}
}

func TestClusterReadinessFollowsDispatch(t *testing.T) {
	now := time.Now()
	online := map[string]bool{"peer": true}
	w := WorkerStatus{Worker: Worker{UpdatedAt: now, Available: true, DeviceID: "peer"}, fresh: true}
	for _, test := range []struct {
		want string
		set  func(*WorkerStatus)
	}{
		{"ready", func(*WorkerStatus) {}},
		{"local", func(v *WorkerStatus) { v.Local = true }},
		{"unknown", func(v *WorkerStatus) { v.DeviceID = "" }},
		{"disconnected", func(v *WorkerStatus) { v.DeviceID = "other" }},
		{"stale", func(v *WorkerStatus) { v.fresh = false }},
		{"busy", func(v *WorkerStatus) { v.PendingJobs = 1 }},
		{"busy", func(v *WorkerStatus) { v.ExecutionSlot = "busy" }},
		{"unavailable", func(v *WorkerStatus) { v.Available = false }},
		{"unavailable", func(v *WorkerStatus) { v.Service = Verify }},
	} {
		v := w
		test.set(&v)
		if state := v.Readiness(online); state != test.want || (state == "ready") != (v.fresh && !v.Local && v.ready(v.PendingJobs, online, nil)) {
			t.Errorf("readiness %q, want %q", state, test.want)
		}
	}
	w.Resources = &hostload.Snapshot{SampledAt: now.Add(-offerLifetime * 2)}
	if w.CurrentResources() != nil || w.Readiness(nil) != "unknown" {
		t.Fatal("used an expired reading or an unavailable link")
	}
	w.Resources.SampledAt = now
	if w.CurrentResources() == nil {
		t.Fatal("offered measurements missing")
	}
}

func TestPublicProfileLabels(t *testing.T) {
	for _, label := range []string{"", "login@example.test", "line\nbreak", "bad/path", "trailing ", strings.Repeat("a", 32), strings.Repeat("글", 33)} {
		if (AgentProfile{Tool: "Claude", AccountAlias: label}).Valid() {
			t.Errorf("accepted private or invalid label %q", label)
		}
	}
	for _, profile := range []AgentProfile{{}, {Tool: "Claude Code", AccountAlias: "작업실-2"}, {Tool: "Antigravity", AccountAlias: "studio.a_2"}} {
		if !profile.Valid() {
			t.Fatalf("rejected public profile %+v", profile)
		}
	}
}

func TestInteractiveWorkersUseHostResourcesAndSeparateQueues(t *testing.T) {
	a, b := testPeer(t, "sender"), testPeer(t, "worker")
	b.LocalDeviceID = func() string { return "studio" }
	a.ConnectedDevices = func() (map[string]bool, error) { return map[string]bool{"studio": true}, nil }
	free := uint64(1024)
	b.LocalResources = func() *hostload.Snapshot {
		return &hostload.Snapshot{AvailableMemoryMiB: &free, TotalMemoryMiB: 16384, SampledAt: time.Now()}
	}
	offer := func(key, alias string) Worker {
		t.Helper()
		w, err := b.Advertise(t.Context(), Advertise{WorkerKey: strings.Repeat(key, 32), Agent: "Claude",
			Profile: AgentProfile{Tool: "Claude", AccountAlias: alias}, Capabilities: "Review", Available: true})
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, b, a, "worker", w.ID)
		return w
	}
	one, two := offer("1", "ui"), offer("2", "docs")
	in := Request{RequestKey: strings.Repeat("3", 32), WorkerID: one.ID, Agent: "Editor", Title: "Review",
		Instructions: "Review the changes", Requirements: "Memory", IfReady: true, MinResources: &ResourceMinimums{AvailableMemoryMiB: 4096},
		OutputPaths: []string{"review.txt"}}
	if _, err := a.Request(t.Context(), in); err == nil {
		t.Fatal("accepted a request above the agent's available memory")
	}
	free = 8192
	offer("1", "ui")
	offer("2", "docs")
	job, err := a.Request(t.Context(), in)
	if err != nil || job.WorkerID != one.ID {
		t.Fatal(job, err)
	}
	ready, err := a.ListWorkers(t.Context(), WorkerFilter{MinResources: in.MinResources})
	if err != nil || len(ready.Workers) != 1 || ready.Workers[0].ID != two.ID {
		t.Fatal("a pending request blocked another account's inbox", ready, err)
	}
	copyRecord(t, a, b, "request", job.ID)
	if _, err := b.Report(t.Context(), Progress{ID: job.ID, WorkerKey: strings.Repeat("2", 32), Status: "working", Note: "Wrong account"}); err == nil {
		t.Fatal("another account claimed a request")
	}
	if _, err := b.Report(t.Context(), Progress{ID: job.ID, WorkerKey: strings.Repeat("1", 32), Status: "working", Note: "Accepted"}); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "report", job.ID)
	ready, err = a.ListWorkers(t.Context(), WorkerFilter{ReadyRemoteOnly: true})
	if err != nil || len(ready.Workers) != 0 {
		t.Fatal("two accounts counted the same PC twice", ready, err)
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
