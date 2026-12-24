package handoff

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Cancel withdraws the caller's own request. A run that has started ends when
// the change reaches the receiving PC.
func (s *Session) Cancel(_ context.Context, in CancelRequest) (Job, error) {
	if !projects.ValidID(in.RequestKey) {
		return Job{}, invalid("provide your private request key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancel(manifest.ScopedID("handoff", s.folderID, in.RequestKey))
}

func (s *Session) cancel(id string) (Job, error) {
	request, err := s.job(id)
	if err != nil {
		return Job{}, err
	}
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil || owner != request.Owner || request.Value.App != nil {
		return Job{}, conflict("only the requester on its originating device can cancel this handoff")
	}
	d, err := s.jobDetail(id, request)
	if err != nil || d.Request.CancelledAt != nil {
		return request.Value, err
	}
	if terminalReport(d.Report.Status) {
		return request.Value, conflict("the handoff already finished; read it with " + GetHandoffTool)
	}
	now := time.Now().UTC()
	request.Value.CancelledAt = &now
	return request.Value, saveRecord(s, "request", id, request)
}

// CanCancel tells whether a person on this PC can end the listed request.
func (s Catalog) CanCancel(row Summary) bool {
	if terminalReport(row.Status) || row.AppStopping {
		return false
	}
	return row.LocalWorker || (row.LocalRequester && (!isAppService(row.Service) || s.CanStopApp(row.ID)))
}

// CancelLocal is used by the desktop on either participating PC.
func (s *Session) CancelLocal(id string) error {
	if s.CanStopApp(id) {
		return s.StopLocalApp(id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	request, err := s.job(id)
	if err != nil {
		return err
	}
	d, err := s.jobDetail(id, request)
	if err != nil || terminalReport(d.Report.Status) {
		return err
	}
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil {
		return err
	}
	if owner == request.Target {
		return s.conclude(id, cancelledByReceiver)
	}
	_, err = s.cancel(id)
	return err
}

// ConfirmCancelled closes a request after its requester cancelled it. Versions
// that do not know the cancellation see the final report.
func (s *Session) ConfirmCancelled(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conclude(id, cancelledByRequester)
}

// SuspendReview tells the requester that nobody works on its review any more. The
// agent signed out, or reviews were turned off, before it was finished.
func (s *Session) SuspendReview(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.detail(id)
	if err != nil || d.Report.Status != "working" {
		return err // It has ended since the request was listed.
	}
	return s.conclude(id, reviewUnavailable)
}

// DeclineWithdrawn closes a request for a program that this PC offers no more.
// The profile can have been restored since the request was listed, and an
// unreadable one says nothing.
func (s *Session) DeclineWithdrawn(secret, id string) error {
	request, err := s.job(id)
	if err != nil {
		return err
	}
	shares, err := s.SharedPaths()
	if err != nil {
		return err
	}
	offered, err := NewProgramLoader(s.State, shares).offers(s.folderID, request.Value.Service, func(p LocalService) bool {
		return p.WorkerID(s.folderID, secret) == request.Value.WorkerID
	})
	if err != nil || offered {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conclude(id, programWithdrawn)
}

// conclude reports on a request that was sent to this installation, which owns
// the report whichever worker key the request names. The caller holds the lock.
func (s *Session) conclude(id string, why reason) error {
	request, err := s.job(id)
	if err != nil {
		return err
	}
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil || owner == "" || owner != request.Target {
		return err
	}
	d, err := s.jobDetail(id, request)
	if err != nil || terminalReport(d.Report.Status) {
		return err
	}
	err = saveRecord(s, "report", id, storedRecord[Report]{Owner: owner, Value: Report{
		Status: why.status(), Code: why.code, Note: why.note, Revision: d.Report.Revision + 1, UpdatedAt: time.Now().UTC(),
	}})
	if err == nil && terminalReport(why.status()) && s.State != "" {
		// A finished run can still have waited to publish its result. One in
		// progress ends in a moment and removes the rest itself.
		os.RemoveAll(filepath.Join(programDirectory(s.State), runPrefix+id))
	}
	return err
}
