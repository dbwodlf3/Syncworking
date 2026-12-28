package handoff

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

func testPeer(t *testing.T, name string) *Session {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "manifest")
	return OpenCatalog(dir, "shared").Bind(t.TempDir(), ".", new(sync.Mutex), func() string { return name }, func() error { return nil })
}

// copyRecord puts a record in place in one step, like the sync engine.
func copyRecord(t *testing.T, from, to *Session, kind, id string) {
	t.Helper()
	b, err := os.ReadFile(from.path(kind, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(to.directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicfile.ReplaceUnflushed(to.path(kind, id), filepath.Dir(to.directory), b); err != nil {
		t.Fatal(err)
	}
}

func writeInput(t *testing.T, s *Session, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.root, name), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestIndependentPNGVerificationResumes(t *testing.T) {
	ctx := t.Context()
	a, b := testPeer(t, "sender"), testPeer(t, "receiver")
	service := LocalService{Name: "verifier", Kind: Verify, Capabilities: "PNG", Tags: []string{"png"}, Indexed: func(File) bool { return true }}
	worker, err := b.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.OfferLocal("A", service); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "worker", worker.ID)
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	writeInput(t, a, "frame.png", img.Bytes())
	in := Request{RequestKey: strings.Repeat("a", 32), Agent: "Editor", Title: "Check preview", Instructions: "Decode preview", Requirements: "PNG",
		Service: Verify, RequiredTags: []string{"png"}, ExpectedPNG: &ImageSize{3, 2}, InputPaths: []string{"frame.png"}}
	job, err := a.Request(ctx, in)
	if err != nil || job.WorkerID != worker.ID {
		t.Fatal(job, err)
	}
	copyRecord(t, a, b, "request", job.ID)
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err := b.detail(job.ID)
	if err != nil || d.Report.Status != "issue" || d.Report.Code != waitingInputs.code {
		t.Fatal(d.Report, err)
	}
	writeInput(t, b, "frame.png", img.Bytes())
	restarted := b.Catalog.Bind(b.root, ".", new(sync.Mutex), func() string { return "renamed PC" }, func() error { return nil })
	if err := restarted.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "report", job.ID)
	d, err = a.detail(job.ID)
	if err != nil || d.Report.Revision != 3 || d.Report.Status != "completed" || !sameSize(d.Report.Evidence.PNG, in.ExpectedPNG) || !slices.Equal(d.Report.Evidence.Inputs, job.Inputs) {
		t.Fatal(d.Report, err)
	}
	in.RequestKey = strings.Repeat("b", 32)
	data := img.Bytes()[:img.Len()-10] // intact header, truncated image
	writeInput(t, a, "frame.png", data)
	writeInput(t, b, "frame.png", data)
	job, err = a.Request(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "request", job.ID)
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err = b.detail(job.ID)
	if err != nil || d.Report.Status != "declined" || d.Report.Code != pngUndecodable.code || !slices.Equal(d.Report.Evidence.Inputs, job.Inputs) {
		t.Fatal("truncated image passed", d.Report, err)
	}
}

func TestRoutingPreservesTargetAcrossRetries(t *testing.T) {
	ctx := t.Context()
	a, b, c := testPeer(t, "A"), testPeer(t, "B"), testPeer(t, "C")
	service := LocalService{Name: "reviewer", Kind: Review, Tags: []string{"linux"}, Capabilities: "Review"}
	bWorker, err := b.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "worker", bWorker.ID)
	writeInput(t, a, "notes.md", []byte("file"))
	in := Request{RequestKey: strings.Repeat("a", 32), Agent: "A", Title: "Review", Instructions: "Read it", Requirements: "Text", Service: Review, RequiredTags: []string{"linux"}, InputPaths: []string{"notes.md"}}
	first, err := a.Request(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	cWorker, err := c.OfferLocal("C", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, c, a, "worker", cWorker.ID)
	retry, err := a.Request(ctx, in)
	if err != nil || first.WorkerID != bWorker.ID || retry.WorkerID != first.WorkerID {
		t.Fatal(first, retry, err)
	}
	in.RequestKey = strings.Repeat("b", 32)
	second, err := a.Request(ctx, in)
	if err != nil || second.WorkerID != cWorker.ID {
		t.Fatal(second, err)
	}
	in.RequestKey = strings.Repeat("c", 32)
	in.RequiredTags = []string{"gpu"}
	if _, err := a.Request(ctx, in); err == nil {
		t.Fatal("routed to a worker missing the tag")
	}
	in.RequestKey, in.Service, in.RequiredTags, in.OutputPaths = strings.Repeat("d", 32), "", nil, []string{"result.md"}
	if _, err := a.Request(ctx, in); err == nil || !strings.Contains(err.Error(), "advertise_worker") {
		t.Fatal("nothing tells how an agent takes requests", err)
	}
	copyRecord(t, a, b, "request", first.ID)
	writeInput(t, b, "notes.md", []byte("file"))
	var reviews int
	service.Review = func(_ context.Context, p ReviewPacket) (string, error) {
		reviews++
		if p.Files["notes.md"] != "file" || p.Question != in.Instructions {
			t.Fatal("incorrect review packet", p)
		}
		return "Checked the supplied text.", nil
	}
	if err := b.Receive(ctx, "B", service, first.ID); err != nil || reviews != 0 {
		t.Fatal("an unindexed input reached the reviewer", err, reviews)
	}
	detail, err := b.detail(first.ID)
	if err != nil || detail.Report.Code != waitingInputs.code {
		t.Fatal("missing index did not defer review", err)
	}
	service.Indexed = func(File) bool { return true }
	// A previous process accepted the work but stopped before examining it.
	_, err = b.Report(ctx, Progress{ID: first.ID, WorkerKey: service.key(b.folderID, "B"), Revision: detail.Report.Revision, Status: "working", Note: "Started"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := b.Receive(ctx, "B", service, first.ID); err != nil {
			t.Fatal(err)
		}
	}
	d, err := b.detail(first.ID)
	if err != nil || reviews != 1 || d.Report.Status != "completed" || d.Report.Revision != 3 {
		t.Fatal(d.Report, reviews, err)
	}
}

func TestDeliveryWaitsForRequesterCopy(t *testing.T) {
	a, b := testPeer(t, "A"), testPeer(t, "B")
	ctx := t.Context()
	key := strings.Repeat("d", 32)
	w, err := b.Advertise(ctx, Advertise{WorkerKey: key, Agent: "Builder", Capabilities: "Build", Available: true})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "worker", w.ID)
	job, err := a.Request(ctx, Request{RequestKey: strings.Repeat("a", 32), WorkerID: w.ID, Agent: "Editor", Title: "Build", Requirements: "Build", Instructions: "Return a report", OutputPaths: []string{"result.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "request", job.ID)
	progress := Progress{ID: job.ID, WorkerKey: key, Status: "working", Note: "Accepted"}
	if _, err := b.Report(ctx, progress); err != nil {
		t.Fatal(err)
	}
	writeInput(t, b, "result.txt", []byte("right"))
	progress.Status, progress.Note, progress.Revision = "completed", "Ready", 1
	report, err := b.Report(ctx, progress)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ConfirmDelivery(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.path("delivery", job.ID)); !os.IsNotExist(err) {
		t.Fatal("worker acknowledged its own output")
	}
	copyRecord(t, b, a, "report", job.ID)
	writeInput(t, a, "result.txt", []byte("wrong"))
	if err := a.ConfirmDelivery(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	d, err := a.detail(job.ID)
	if err != nil || d.Delivery != nil {
		t.Fatal("same-size stale output acknowledged", d.Delivery, err)
	}
	writeInput(t, a, "result.txt", []byte("right"))
	if err := a.ConfirmDelivery(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "delivery", job.ID)
	d, err = b.detail(job.ID)
	if err != nil || d.Delivery == nil || d.Delivery.Revision != report.Revision || !slices.Equal(d.Delivery.Outputs, report.Outputs) {
		t.Fatal(d.Delivery, err)
	}
}

// replyFrom answers on one PC, whose clock is wrong, and delivers it to the other.
func replyFrom(t *testing.T, requester, worker *Session, jobID string, reply Reply, skew time.Duration) {
	t.Helper()
	if _, err := requester.Reply(t.Context(), reply); err != nil {
		t.Fatal(err)
	}
	request, err := requester.job(jobID)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(skew)
	request.Value.RepliedAt = &at
	if err := saveRecord(worker, "request", jobID, request); err != nil {
		t.Fatal(err)
	}
}

// An agent does not say which reply it has seen when it asks. Whose turn it is
// does not depend on the clocks of the two PCs either.
func TestAgentQuestionsFollowRepliesAcrossClockSkew(t *testing.T) {
	ctx := t.Context()
	for _, skew := range []time.Duration{-time.Hour, time.Hour} {
		requester, worker := testPeer(t, "requester"), testPeer(t, "worker")
		workerKey, requestKey := strings.Repeat("a", 32), strings.Repeat("c", 32)
		offer, err := worker.Advertise(ctx, Advertise{WorkerKey: workerKey, Agent: "B", Capabilities: "Editing", Available: true})
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, worker, requester, "worker", offer.ID)
		writeInput(t, requester, "notes.md", []byte("notes"))
		job, err := requester.Request(ctx, Request{RequestKey: requestKey, WorkerID: offer.ID, Agent: "A", Title: "Edit notes",
			Instructions: "Shorten the notes", Requirements: "None", InputPaths: []string{"notes.md"}, OutputPaths: []string{"short.md"}})
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, requester, worker, "request", job.ID)
		for i, note := range []string{"Which file?", "Which revision?", "Which revision?"} {
			// A reply can lead to a different question or leave the same one open.
			turn := uint64(i)
			question := Progress{ID: job.ID, WorkerKey: workerKey, Status: "issue", Note: note, Revision: turn}
			if _, err := worker.Report(ctx, question); err != nil {
				t.Fatal(err)
			}
			if d, err := worker.detail(job.ID); err != nil || d.replied() {
				t.Fatalf("clock %v: question %d is taken as answered: %+v, %v", skew, turn, d.Report, err)
			}
			replyFrom(t, requester, worker, job.ID, Reply{RequestKey: requestKey, Revision: turn, Note: fmt.Sprint("Answer ", turn)}, skew)
			if d, err := worker.detail(job.ID); err != nil || !d.replied() {
				t.Fatalf("clock %v: answer %d is not noticed: %+v, %v", skew, turn, d.Report, err)
			}
			// An agent that repeats a call without an answer has not read the reply.
			if _, err := worker.Report(ctx, question); err != nil {
				t.Fatal(err)
			}
			if d, err := worker.detail(job.ID); err != nil || !d.replied() {
				t.Fatalf("clock %v: a repeated call hides answer %d: %+v, %v", skew, turn, d.Report, err)
			}
		}
	}
}

func TestIssueRetriesTrackRepliesAcrossClockSkew(t *testing.T) {
	ctx := t.Context()
	a, b := testPeer(t, "sender"), testPeer(t, "receiver")
	service := LocalService{Name: "reviewer", Kind: Review, Capabilities: "Review", Indexed: func(File) bool { return true }}
	worker, err := b.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "worker", worker.ID)
	for _, side := range []*Session{a, b} {
		writeInput(t, side, "notes.md", []byte("notes"))
	}
	in := Request{RequestKey: strings.Repeat("c", 32), Agent: "A", Title: "Review", Instructions: "Review notes",
		Requirements: "Text", Service: Review, InputPaths: []string{"notes.md"}}
	job, err := a.Request(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "request", job.ID)
	reply := func(revision uint64, note string, skew time.Duration) {
		t.Helper()
		replyFrom(t, a, b, job.ID, Reply{RequestKey: in.RequestKey, Revision: revision, Note: note}, skew)
	}
	var calls int
	service.Review = func(_ context.Context, packet ReviewPacket) (string, error) {
		calls++
		if calls == 1 {
			// A reply can arrive while the previous review is still running.
			reply(0, "First clarification", -time.Hour)
		} else if calls == 2 && !strings.Contains(packet.Question, "First clarification") {
			t.Fatal("the review omitted the new clarification")
		}
		return "", nil // Provider unavailable.
	}
	receive := func(wantCalls int, seen uint64) Detail {
		t.Helper()
		if err := b.Receive(ctx, "B", service, job.ID); err != nil {
			t.Fatal(err)
		}
		d, err := b.detail(job.ID)
		if err != nil || calls != wantCalls || d.Report.Code != reviewUnavailable.code ||
			d.Report.ObservedReplyRevision == nil || *d.Report.ObservedReplyRevision != seen {
			t.Fatalf("calls = %d, report = %+v, error = %v", calls, d.Report, err)
		}
		return d
	}
	receive(1, 0)
	receive(2, 1) // A clock behind the receiver cannot hide a new reply.
	reply(1, "Another clarification", time.Hour)
	receive(3, 2)
	d := receive(3, 2) // A clock ahead cannot bypass the provider backoff.
	for revision, growth := range map[uint64]time.Duration{2: 1, 4: 2, 200: 64} {
		for _, lasting := range []struct {
			why   reason
			first time.Duration
		}{{reviewUnavailable, 5 * time.Minute}, {storageProblem, time.Minute}} {
			d.Report.Code, d.Report.Revision = lasting.why.code, revision
			if next := d.Report.UpdatedAt.Add(lasting.first * growth); d.retryIssue(next.Add(-time.Second)) || !d.retryIssue(next) {
				t.Errorf("%s at revision %d is not tried again after %v", lasting.why.code, revision, lasting.first*growth)
			}
		}
	}
	d.Report.Code, d.Report.ObservedReplyRevision = reviewUnavailable.code, nil // Legacy report.
	if !d.retryIssue(d.Report.UpdatedAt) {
		t.Fatal("a reply to a legacy issue was ignored")
	}
}

func TestRepeatedIssueAcknowledgesEachReplyOnce(t *testing.T) {
	a, b := testPeer(t, "sender"), testPeer(t, "receiver")
	ctx := t.Context()
	service := LocalService{Name: "reviewer", Kind: Review, Capabilities: "Review"}
	worker, err := b.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, b, a, "worker", worker.ID)
	writeInput(t, a, "notes.md", []byte("still in transit"))
	in := Request{RequestKey: strings.Repeat("d", 32), Agent: "A", Title: "Review", Instructions: "Review notes",
		Requirements: "Text", Service: Review, InputPaths: []string{"notes.md"}}
	job, err := a.Request(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "request", job.ID)
	if err := b.Receive(ctx, "B", service, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Reply(ctx, Reply{RequestKey: in.RequestKey, Note: "Retry please"}); err != nil {
		t.Fatal(err)
	}
	copyRecord(t, a, b, "request", job.ID)
	for range 2 {
		if err := b.Receive(ctx, "B", service, job.ID); err != nil {
			t.Fatal(err)
		}
	}
	d, err := b.detail(job.ID)
	if err != nil || d.Report.Code != waitingInputs.code || d.Report.Revision != 2 || *d.Report.ObservedReplyRevision != 1 {
		t.Fatalf("repeated issue was not acknowledged exactly once: %+v, %v", d.Report, err)
	}
	// Each failed copy counts, because the next one waits longer.
	progress := Progress{ID: job.ID, WorkerKey: service.key(b.folderID, "B"), observedReply: d.Report.ObservedReplyRevision}
	for revision := uint64(2); revision < 4; revision++ {
		progress.Revision = revision
		if report, err := b.Report(ctx, progress.because(storageProblem)); err != nil || report.Revision != revision+1 {
			t.Fatal(report, err)
		}
	}
}

func TestNegativeCheckIsAResult(t *testing.T) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code, service string
		content       []byte
		size          *ImageSize
		params        map[string]string
	}{
		{"failed.png-size", Verify, img.Bytes(), &ImageSize{4, 4}, map[string]string{"actual": "3 × 2", "expected": "4 × 4"}},
		{"declined.not-text", Review, []byte("a\x00b"), nil, nil},
		{"declined.too-large", Review, make([]byte, reviewLimit+1), nil, nil},
	} {
		sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
		service := LocalService{Name: "checker", Kind: tc.service, Capabilities: "Check", Indexed: func(File) bool { return true }}
		offer, err := worker.OfferLocal("B", service)
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, worker, sender, "worker", offer.ID)
		writeInput(t, sender, "input", tc.content)
		writeInput(t, worker, "input", tc.content)
		job, err := sender.Request(t.Context(), Request{RequestKey: strings.Repeat("e", 32), Agent: "Editor", Title: "Check", Instructions: "Check it",
			Requirements: "None", Service: tc.service, ExpectedPNG: tc.size, InputPaths: []string{"input"}})
		if err != nil {
			t.Fatal(err)
		}
		copyRecord(t, sender, worker, "request", job.ID)
		if err := worker.Receive(t.Context(), "B", service, job.ID); err != nil {
			t.Fatal(err)
		}
		d, err := worker.detail(job.ID)
		if err != nil || d.Report.Code != tc.code || d.Report.Status != "declined" || !maps.Equal(d.Report.Params, tc.params) {
			t.Fatalf("%s: %+v, %v", tc.code, d.Report, err)
		}
		if pending, err := worker.pendingWork(t.Context()); err != nil || len(pending.onDevice)+len(pending.open) != 0 {
			t.Fatal("the answered request still occupies its PC", pending, err)
		}
	}
}

func TestDamagedOwnOfferIsWrittenAgain(t *testing.T) {
	s := testPeer(t, "worker")
	service := LocalService{Name: "checker", Kind: Verify, Capabilities: "Check"}
	offer, err := s.OfferLocal("B", service)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path("worker", offer.ID), make([]byte, 300), 0600); err != nil {
		t.Fatal(err)
	}
	if again, err := s.OfferLocal("B", service); err != nil || again.ID != offer.ID {
		t.Fatal(again, err)
	}
	if record, found, err := readRecord[Worker](s.Catalog, "worker", offer.ID); err != nil || !found || !record.Value.Available {
		t.Fatal(record, found, err)
	}
}

func TestSameReplyCanBeSentAgain(t *testing.T) {
	sender, worker := testPeer(t, "sender"), testPeer(t, "worker")
	verifyJob(t, sender, worker, "1")
	reply := Reply{RequestKey: strings.Repeat("1", 32), Note: "Retry, please."}
	for _, tc := range []struct{ sent, stored uint64 }{{0, 1}, {0, 1}, {1, 2}, {1, 2}} {
		reply.Revision = tc.sent
		if job, err := sender.Reply(t.Context(), reply); err != nil || job.ReplyRevision != tc.stored {
			t.Fatalf("reply to revision %d stored as %d, want %d: %v", tc.sent, job.ReplyRevision, tc.stored, err)
		}
	}
	reply.Note = "Something else"
	if _, err := sender.Reply(t.Context(), reply); err == nil || !strings.Contains(err.Error(), "latest reply_revision") {
		t.Fatal(err)
	}
}
