package handoff

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func testPeer(t *testing.T, name string) *Session {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "manifest")
	return OpenCatalog(dir, "shared").Bind(t.TempDir(), ".", new(sync.Mutex), func() string { return name }, func() bool { return true })
}

func copyRecord(t *testing.T, from, to *Session, kind, id string) {
	t.Helper()
	b, err := os.ReadFile(from.path(kind, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(to.directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to.path(kind, id), b, 0600); err != nil {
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
	if err != nil || d.Report.Status != "issue" || d.Report.Note != waitingInputs {
		t.Fatal(d.Report, err)
	}
	writeInput(t, b, "frame.png", img.Bytes())
	restarted := b.Catalog.Bind(b.root, ".", new(sync.Mutex), func() string { return "renamed PC" }, func() bool { return true })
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
	if err != nil || d.Report.Status != "issue" || d.Report.Evidence != nil {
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
	if (Worker{Service: Review, Available: true, UpdatedAt: time.Now().Add(-2 * offerLifetime)}).matches(Request{Service: Review}, time.Now()) {
		t.Fatal("stale offer eligible")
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
	if err != nil || detail.Report.Note != waitingInputs {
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
		if _, err := a.Reply(ctx, Reply{RequestKey: in.RequestKey, Revision: revision, Note: note}); err != nil {
			t.Fatal(err)
		}
		request, err := a.job(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(skew)
		request.Value.RepliedAt = &at
		if err := saveRecord(b, "request", job.ID, request); err != nil {
			t.Fatal(err)
		}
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
		if err != nil || calls != wantCalls || d.Report.Note != providerUnavailable ||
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
	if !d.retryIssue(d.Report.UpdatedAt.Add(5 * time.Minute)) {
		t.Fatal("the receiver never retried a provider outage")
	}
	d.Report.ObservedReplyRevision = nil // Legacy report.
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
	writeInput(t, a, "notes.md", make([]byte, reviewLimit+1))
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
	if err != nil || d.Report.Status != "issue" || d.Report.Revision != 2 || d.retryIssue(time.Now()) {
		t.Fatalf("repeated issue was not acknowledged exactly once: %+v, %v", d.Report, err)
	}
}
