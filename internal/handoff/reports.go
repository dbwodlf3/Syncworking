package handoff

import (
	"context"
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
	if old.Status == in.Status && old.Note == in.Note {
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
	var report Report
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
			return report, conflict("inputs do not match yet; verify inputs and report an issue or wait for sync")
		}
	}
	if in.Status == "completed" {
		outputs, err = s.snapshotFiles(ctx, d.Request.OutputPaths)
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
	report = Report{Status: in.Status, Note: in.Note, Revision: in.Revision + 1, UpdatedAt: time.Now().UTC(), Outputs: outputs}
	return report, saveRecord(s, "report", in.ID, storedRecord[Report]{Owner: owner, Value: report})
}
