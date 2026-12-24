package handoff

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setTime(t *testing.T, file string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

func verifyJob(t *testing.T, sender, worker *Session, key string) Job {
	t.Helper()
	offer, err := worker.OfferLocal("B", LocalService{Name: "verifier", Kind: Verify, Capabilities: "Check"})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, worker, sender, "worker", offer.ID)
	writeInput(t, sender, "notes.txt", []byte("notes"))
	job, err := sender.Request(t.Context(), Request{RequestKey: strings.Repeat(key, 32), Agent: "Editor", Title: "Check notes",
		Instructions: "Compare the notes", Requirements: "None", Service: Verify, WorkerID: offer.ID, InputPaths: []string{"notes.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, sender, worker, "request", job.ID)
	return job
}

func TestFinishedRequestIsReadOnce(t *testing.T) {
	sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
	job := verifyJob(t, sender, worker, "1")
	if err := worker.conclude(job.ID, inputsTooLarge); err != nil {
		t.Fatal(err)
	}
	request, report := worker.path("request", job.ID), worker.path("report", job.ID)
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	damage := bytes.Repeat([]byte(" "), len(data))
	rows := func() int {
		t.Helper()
		list, err := worker.List(t.Context(), Filter{})
		if err != nil {
			t.Fatal(err)
		}
		return len(list.Handoffs)
	}
	replace := func(content []byte, at time.Time) {
		t.Helper()
		if err := os.WriteFile(report, content, 0600); err != nil {
			t.Fatal(err)
		}
		setTime(t, report, at)
	}
	// A second write within the resolution of a timestamp has to be noticed. A time
	// that is more than two seconds ahead counts as old.
	recent, old := time.Now().Add(1900*time.Millisecond), time.Now().Add(-time.Hour)
	replace(data, recent)
	if rows() != 1 {
		t.Fatal("missing the finished request")
	}
	replace(damage, recent)
	if rows() != 0 {
		t.Fatal("remembered a file that was just written")
	}
	setTime(t, request, old)
	replace(data, old)
	if rows() != 1 {
		t.Fatal("missing the finished request")
	}
	replace(damage, old)
	if rows() != 1 {
		t.Fatal("read a finished request again")
	}
	replace(damage, old.Add(time.Minute))
	if rows() != 0 {
		t.Fatal("missed a change")
	}
	replace(data, old)
	if rows() != 1 {
		t.Fatal("a damaged record was remembered for its next version")
	}
}

func TestOfferIsCurrentWhileItsPCRenewsIt(t *testing.T) {
	sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
	offer, err := worker.OfferLocal("B", LocalService{Name: "verifier", Kind: Verify, Capabilities: "Check"})
	if err != nil {
		t.Fatal(err)
	}
	record, _, err := readRecord[Worker](worker.Catalog, "worker", offer.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The clock of the worker's PC is an hour late.
	behind := time.Now().Add(-time.Hour)
	if err := os.MkdirAll(sender.directory, 0700); err != nil {
		t.Fatal(err)
	}
	arrives := func(renewal int) bool {
		t.Helper()
		record.Value.UpdatedAt = behind.Add(time.Duration(renewal) * 2 * time.Minute)
		if err := saveRecord(sender, "worker", offer.ID, record); err != nil {
			t.Fatal(err)
		}
		setTime(t, sender.path("worker", offer.ID), record.Value.UpdatedAt)
		list, err := sender.ListWorkers(t.Context(), WorkerFilter{})
		if err != nil || len(list.Workers) != 1 {
			t.Fatal(list, err)
		}
		return list.Workers[0].Available
	}
	if arrives(0) || arrives(1) {
		t.Fatal("an old offer that arrived late looks current")
	}
	if !arrives(2) {
		t.Fatal("a renewed offer was judged by the other PC's clock")
	}
	if !sender.fresh(record.Value, time.Now().Add(offerLifetime-time.Minute)) || sender.fresh(record.Value, time.Now().Add(offerLifetime+time.Minute)) {
		t.Fatal("wrong lifetime of a renewed offer")
	}
}

func TestOnlyWorkThatOccupiesAPCIsPending(t *testing.T) {
	const owner = "abcdefabcdefabcdefabcdef"
	automatic, manual, gone := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	for name, tc := range map[string]struct {
		worker, service string
		why             *reason
		busy, asked     int // Jobs in front of the automatic service and of the interactive worker.
	}{
		"queued check":              {automatic, Verify, nil, 1, 1},
		"files in transit":          {automatic, Verify, &waitingInputs, 0, 0},
		"open question":             {automatic, Review, &reviewUnavailable, 0, 0},
		"running program":           {gone, "compute.old", &runningProgram, 1, 1},
		"unpublished result":        {automatic, "compute.old", &publishingResult, 0, 0},
		"review without its agent":  {gone, Review, &checkingInputs, 0, 0},
		"service not offered":       {gone, "compute.old", nil, 0, 0},
		"finished":                  {automatic, Verify, &inputsNotText, 0, 0},
		"interactive, not accepted": {manual, "", nil, 0, 1},
		"interactive, accepted":     {manual, "", &checkingInputs, 1, 1},
		"interactive worker left":   {gone, "", &checkingInputs, 0, 0},
	} {
		s := testPeer(t, "editor")
		if err := os.MkdirAll(s.directory, 0700); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		for id, service := range map[string]string{automatic: Verify, manual: ""} {
			offer := Worker{ID: id, Service: service, Available: true, UpdatedAt: now}
			if err := saveRecord(s, "worker", id, storedRecord[Worker]{Owner: owner, Value: offer}); err != nil {
				t.Fatal(err)
			}
		}
		job := Job{ID: strings.Repeat("d", 32), WorkerID: tc.worker, Service: tc.service, CreatedAt: now, Inputs: []File{{Path: "a.txt", SHA256: strings.Repeat("0", 64)}}}
		if tc.service != Verify && tc.service != Review {
			job.OutputPaths = []string{"handoffs/" + job.ID + "/result.txt"}
		}
		if err := saveRecord(s, "request", job.ID, storedRecord[Job]{Owner: owner, Target: owner, Value: job}); err != nil {
			t.Fatal(err)
		}
		if tc.why != nil {
			report := Report{Status: tc.why.status(), Code: tc.why.code, Note: tc.why.note, Revision: 1, UpdatedAt: now}
			if err := saveRecord(s, "report", job.ID, storedRecord[Report]{Owner: owner, Value: report}); err != nil {
				t.Fatal(err)
			}
		}
		pending, err := s.pendingWork(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		before := func(id string) int { return pending.before(storedRecord[Worker]{Owner: owner, Value: Worker{ID: id}}) }
		if before(automatic) != tc.busy || before(manual) != tc.asked {
			t.Errorf("%s: %d jobs before the service and %d before the agent, want %d and %d", name, before(automatic), before(manual), tc.busy, tc.asked)
		}
	}
}

func TestDifferentResultIsReadAgainAfterItChanged(t *testing.T) {
	sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
	job := verifyJob(t, sender, worker, "1")
	arrived := func(content string, at time.Time) bool {
		t.Helper()
		writeInput(t, worker, "notes.txt", []byte(content))
		setTime(t, filepath.Join(worker.root, "notes.txt"), at)
		ready, err := worker.arrived(t.Context(), job.ID, job.Inputs)
		if err != nil {
			t.Fatal(err)
		}
		return ready
	}
	at := time.Now().Add(-time.Hour)
	if arrived("longer notes", at) || arrived("other", at) {
		t.Fatal("accepted a different file")
	}
	if arrived("notes", at) {
		t.Fatal("read an unchanged file again")
	}
	if !arrived("notes", at.Add(time.Minute)) {
		t.Fatal("missed the expected file")
	}
}

func TestRequesterLearnsThatItsInputsChanged(t *testing.T) {
	sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
	job := verifyJob(t, sender, worker, "1")
	service := LocalService{Name: "verifier", Kind: Verify, Indexed: func(File) bool { return false }}
	if err := worker.Receive(t.Context(), "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, worker, sender, "report", job.ID)
	setTime(t, filepath.Join(sender.root, "notes.txt"), time.Now().Add(-time.Hour))
	if row := onlyRow(t, sender); row.State != "waiting" || row.InputsChanged {
		t.Fatalf("a file in transit is shown as %+v", row)
	}
	// A build writes the same text again, and an editor other text of that size.
	// Their times tell nothing, so the receiver compares the contents.
	for i, content := range []string{"notes", "NOTES"} {
		writeInput(t, sender, "notes.txt", []byte(content))
		setTime(t, filepath.Join(sender.root, "notes.txt"), time.Now().Add(time.Duration(i+1)*time.Hour))
		row := onlyRow(t, sender)
		if row.InputsChanged || !row.InputsUnread() {
			t.Fatalf("judged %q by its time: %+v", content, row)
		}
		if err := sender.CompareInputs(t.Context(), job.ID); err != nil {
			t.Fatal(err)
		}
		if row := onlyRow(t, sender); row.InputsChanged != (content != "notes") || row.InputsUnread() {
			t.Fatalf("after %q was read, the request is shown as %+v", content, row)
		}
	}
	writeInput(t, sender, "notes.txt", []byte("longer notes"))
	if !onlyRow(t, sender).InputsChanged {
		t.Fatal("the request still waits for the text that a longer one replaced")
	}
	if row := onlyRow(t, worker); row.InputsChanged || row.InputsUnread() {
		t.Fatal("told the worker instead of the requester")
	}
}
