package handoff

import (
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

func TestAutomaticAssignmentPrefersRoom(t *testing.T) {
	a := testPeer(t, "requester")
	offers := map[string]string{}
	for name, cpus := range map[string]int{"laptop": 8, "workstation": 24, "desktop": 12, "unmeasured": 0} {
		b := testPeer(t, name)
		idle, free := 75, uint64(8<<10)
		p := LocalService{Name: "verify", Kind: Verify, Capabilities: "Check files"}
		if cpus > 0 {
			p.Resources = &hostload.Snapshot{SampledAt: time.Now().UTC(), LogicalCPUs: cpus, CPUIdlePercent: &idle, AvailableMemoryMiB: &free, TotalMemoryMiB: 16 << 10}
		}
		w, err := b.OfferLocal(name, p)
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, b, a, "worker", w.ID)
		offers[w.ID] = name
	}
	writeInput(t, a, "notes.txt", []byte("ready"))
	// Every PC gets one job before any gets a second one, the largest first.
	for i, want := range []string{"workstation", "desktop", "laptop", "unmeasured", "workstation"} {
		job, err := a.Request(t.Context(), Request{RequestKey: strings.Repeat(string(rune('1'+i)), 32), Agent: "Editor", Title: "Verify notes",
			Instructions: "Verify input", Requirements: "SHA-256", Service: Verify, InputPaths: []string{"notes.txt"}})
		if err != nil {
			t.Fatal(err)
		}
		if got := offers[job.WorkerID]; got != want {
			t.Fatalf("job %d went to %q, want %q", i+1, got, want)
		}
	}
}
