package handoff

import (
	"context"
	"errors"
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

// because fills in the next report of an automatic service.
func (in Progress) because(why reason) Progress {
	in.Status, in.Note, in.code, in.params = why.status(), why.note, why.code, why.params
	return in
}

var errInputsPending = conflict("inputs do not match yet; verify inputs and report an issue or wait for sync")
var errPublishedResult = conflict("the published result no longer matches the program output")
var errResultUnreadable = errors.New("the published result cannot be read right now")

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
	if d.Request.CancelledAt != nil && !terminalReport(old.Status) && in.code != cancelledByRequester.code {
		return d, "", false, conflict("the requester cancelled this handoff; stop working on it")
	}
	// A new clarification can leave the worker blocked on the same issue.
	// Acknowledge that reply once, even if the issue text is identical. Another
	// failed copy of the inputs counts too, because it lengthens the next pause.
	// A manual worker repeating the current revision has read the answer.
	// A retry of an older revision must leave that answer visible.
	repeatedQuestion := in.Status == "issue" && in.observedReply == nil && in.Revision == old.Revision && d.replied()
	if old.Status == in.Status && old.Note == in.Note && !repeatedQuestion && in.code != storageProblem.code &&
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
		inputs := d.Request.Inputs
		if d.Report.Status == "issue" {
			// The worker can have begun to change a file that is also a result.
			inputs = slices.DeleteFunc(slices.Clone(inputs), func(f File) bool { return slices.Contains(d.Request.OutputPaths, f.Path) })
		}
		arrived, err := s.arrived(ctx, in.ID, inputs)
		if err != nil {
			return report, err
		}
		if !arrived {
			return report, errInputsPending
		}
	}
	if in.Status == "completed" {
		if d.Request.Service != "" && evidence == nil {
			return report, conflict("the receiving service must record its input evidence")
		}
		if outputs = expected; expected != nil {
			err = s.stillPublished(ctx, expected)
		} else {
			outputs, err = s.snapshotFiles(ctx, d.Request.OutputPaths)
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
	if in.Status == "issue" && in.observedReply == nil {
		// Only the receiving service says which reply it has seen. An agent asks
		// after every reply that is here by now. The clocks need no comparison then.
		in.observedReply = &d.Request.ReplyRevision
	}
	report = Report{Status: in.Status, Note: in.Note, Code: in.code, Params: in.params, Revision: in.Revision + 1, UpdatedAt: time.Now().UTC(),
		Outputs: outputs, Evidence: evidence, ObservedReplyRevision: in.observedReply}
	return report, saveRecord(s, "report", in.ID, storedRecord[Report]{Owner: owner, Value: report})
}
