package handoff

import (
	"context"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func workerStatus(status string) bool {
	switch status {
	case "working", "issue", "completed", "declined":
		return true
	}
	return false
}

func terminalReport(status string) bool { return status == "completed" || status == "declined" }

var errInputsPending = conflict("inputs do not match yet; verify inputs and report an issue or wait for sync")
var errPublishedResult = conflict("the published result no longer matches the program output")

// prepareReport checks the intended worker and revision under the writer lock.
func (s *Session) prepareReport(in Progress) (Detail, string, bool, error) {
	var d Detail
	request, err := s.job(in.ID)
	if err != nil {
		return d, "", false, err
	}
	id := manifest.ScopedID("worker", s.folderID, in.WorkerKey)
	owner, err := manifest.WriterID(s.directory)
	if err != nil {
		return d, "", false, err
	}
	if id != request.Value.WorkerID || request.Target != owner {
		return d, "", false, conflict("only the targeted worker on its originating device can report")
	}
	d, err = s.jobDetail(in.ID, request)
	if err != nil {
		return d, "", false, err
	}
	old := d.Report
	// A new clarification can leave the worker blocked on the same issue.
	// Acknowledge that reply once, even if the issue text is identical.
	if old.Status == in.Status && old.Note == in.Note &&
		(in.observedReply == nil || (old.ObservedReplyRevision != nil && *old.ObservedReplyRevision >= *in.observedReply)) {
		return d, owner, true, nil
	}
	if terminalReport(old.Status) || old.Revision != in.Revision {
		return d, "", false, conflict("the handoff changed or finished; reread its latest revision")
	}
	if in.Status == "completed" && old.Status != "working" {
		return d, "", false, conflict("accept or resume the handoff before completing it")
	}
	return d, owner, false, nil
}

func (s *Session) Report(ctx context.Context, in Progress) (Report, error) {
	return s.report(ctx, in, nil, nil)
}

func (s *Session) report(ctx context.Context, in Progress, evidence *Evidence, expected []File) (Report, error) {
	var report Report
	if in.Status != "issue" {
		in.observedReply = nil
	}
	if !projects.ValidID(in.WorkerKey) || !textWithin(in.Note, 2048) || !workerStatus(in.Status) {
		return report, invalid("provide your private worker key, a valid report status and a note (up to 2048 bytes)")
	}
	s.mu.Lock()
	d, _, retry, err := s.prepareReport(in)
	s.mu.Unlock()
	if err != nil || retry {
		return d.Report, err
	}
	var outputs []File
	if in.Status == "working" && d.Report.Status != "working" {
		verification, err := s.verifyFiles(ctx, d.Request.Inputs)
		if err != nil {
			return report, err
		}
		if !verification.AllReady {
			return report, errInputsPending
		}
	}
	if in.Status == "completed" {
		if d.Request.Service != "" && evidence == nil {
			return report, conflict("the receiving service must record its input evidence")
		}
		outputs, err = s.snapshotFiles(ctx, d.Request.OutputPaths)
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if expected != nil && (err != nil || !slices.Equal(outputs, expected)) {
			return report, errPublishedResult
		}
		if err != nil {
			return report, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, owner, retry, err := s.prepareReport(in)
	if err != nil || retry {
		return d.Report, err
	}
	report = Report{Status: in.Status, Note: in.Note, Revision: in.Revision + 1, UpdatedAt: time.Now().UTC(),
		Outputs: outputs, Evidence: evidence, ObservedReplyRevision: in.observedReply}
	return report, saveRecord(s, "report", in.ID, storedRecord[Report]{Owner: owner, Value: report})
}
