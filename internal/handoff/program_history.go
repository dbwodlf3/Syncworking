package handoff

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

// A delayed request can outlive the private profile that determined its
// worker ID. Keep only the service and profile digest beside the writer ID.
// The receiver secret is still required to reproduce the worker key.
type programIdentity struct{ Service, Digest string }

const programHistoryLimit = 128

func programKey(folderID, secret, digest string) string {
	return manifest.ScopedID("program-"+digest, folderID, secret)
}

func (s Catalog) programHistoryPath() string {
	return filepath.Join(filepath.Dir(s.directory), "programs-"+s.folderID+".local.json")
}

// Called under the writer lock only when publishing an offer.
func (s Catalog) rememberProgram(service, digest string) error {
	var history []programIdentity
	path := s.programHistoryPath()
	if _, err := manifest.Read(path, &history); err != nil {
		return err
	}
	entry := programIdentity{service, digest}
	if slices.Contains(history, entry) {
		return nil
	}
	history = append(history, entry)
	return atomicfile.WriteJSON(path, history[max(0, len(history)-programHistoryLimit):])
}

// WithdrawalPlanner returns a decline only for a queued job targeting a
// profile this installation can identify. It never reconstructs a program.
type WithdrawalPlanner func(Summary) (func(context.Context) error, error)

// PlanWithdrawals is scoped to one pass over one folder. Only missing local
// services need the private history. Read it and derive worker IDs at most
// once per pass, even if many older requests arrive together.
func (s *Session) PlanWithdrawals(secret, state string) WithdrawalPlanner {
	type target struct {
		programIdentity
		key string
	}
	var workers map[string]target
	return func(job Summary) (func(context.Context) error, error) {
		if !job.LocalWorker || job.LocalRequester || (job.Status != "requested" && job.Status != "issue") ||
			(!isProgramService(job.Service) && !isAppService(job.Service)) || state == "" || s.SharedPaths == nil {
			return nil, nil
		}
		if workers == nil {
			workers = make(map[string]target)
			var history []programIdentity
			if _, err := manifest.Read(s.programHistoryPath(), &history); err != nil {
				return nil, err
			}
			for _, entry := range history {
				key := programKey(s.folderID, secret, entry.Digest)
				workers[manifest.ScopedID("worker", s.folderID, key)] = target{entry, key}
			}
		}
		w, ok := workers[job.WorkerID]
		if !ok || w.Service != job.Service {
			return nil, nil
		}
		return func(ctx context.Context) error {
			return s.declineWithdrawn(ctx, state, job, w.Digest, w.key)
		}, nil
	}
}

func (s *Session) declineWithdrawn(ctx context.Context, state string, job Summary, digest, key string) error {
	// The profile may have been restored while this job waited for a slot.
	// An unreadable configuration is inconclusive and can be retried later.
	shares, err := s.SharedPaths()
	if err != nil {
		return err
	}
	services, err := LoadPrograms(state, s.folderID, shares)
	if err != nil {
		return err
	}
	for _, p := range services {
		if p.Program.identity == digest {
			return nil
		}
	}
	record, err := s.job(job.ID)
	if err != nil || record.Owner == record.Target || record.Value.WorkerID != job.WorkerID || record.Value.Service != job.Service {
		return err
	}
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil || owner == "" || record.Target != owner {
		return err
	}
	if app := record.Value.App; app != nil && app.WorkerPublic != appPublic(s.folderID, key) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = s.Report(ctx, Progress{ID: job.ID, WorkerKey: key, Revision: job.Revision, Status: "declined", Note: errProgramWithdrawn.Error()})
	return err
}
