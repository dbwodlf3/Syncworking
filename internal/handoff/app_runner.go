package handoff

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

func sameAppSession(a, b Job) bool {
	return a.App != nil && b.App != nil && a.ID == b.ID && a.WorkerID == b.WorkerID && a.Service == b.Service &&
		a.App.PublicKey == b.App.PublicKey && a.App.WorkerPublic == b.App.WorkerPublic && slices.Equal(a.Inputs, b.Inputs)
}

// A stop can overtake a script in transit. Close an outstanding signed step
// so the requester can distinguish an interruption from a missing response.
func (s *Session) cancelPendingAppStep(key string, job Job, cause error) error {
	current, err := s.detail(job.ID)
	if err != nil {
		return err
	}
	if !sameAppSession(job, current.Request) {
		return conflict("the signed app session changed before it ended")
	}
	sequence := current.Request.App.Sequence
	if sequence == 0 {
		return nil
	}
	receipt, err := s.appResult(current.Request, sequence)
	if err != nil || receipt != nil {
		return err
	}
	return s.writeAppResult(key, current, AppResult{Status: "cancelled", Error: publicAppError(cause)})
}

// The control reader stays responsive while a native render is in progress.
// At most one unacknowledged script can be published by an ordinary client.
func (s *Session) watchApp(ctx context.Context, cancel context.CancelCauseFunc, p *Program, job Job, steps chan<- Job) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	seen := job.App.Sequence
	unreadable := 0
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if n%10 == 0 && errors.Is(s.checkOffered(p), programWithdrawn) {
			cancel(programWithdrawn)
			return
		}
		r, err := s.job(job.ID)
		if err == nil && (!s.validAppRequest(r) || !sameAppSession(job, r.Value)) {
			cancel(controlsChanged)
			return
		}
		var stopping bool
		if err == nil {
			stopping, err = s.stopPending(r.Value)
		}
		if err != nil {
			// A sync rename can cross the catalog's stat/open identity check.
			// Keep the live app, and dispatch nothing until a stable read.
			unreadable++
			if unreadable < 4 {
				continue
			}
			cancel(controlsUnreadable)
			return
		}
		unreadable = 0
		if stopping {
			cancel(appStopped)
			return
		}
		if r.Value.App.Sequence == seen {
			continue
		}
		if r.Value.App.Sequence != seen+1 {
			cancel(controlsChanged)
			return
		}
		seen++
		select {
		case steps <- r.Value:
		case <-ctx.Done():
			return
		}
	}
}

// persist writes a record of a live app again while another program, such as a
// virus scanner or a backup, keeps the earlier one open. The app and the unsaved
// work in it would be lost otherwise.
func persist(ctx context.Context, write func() error) error {
	for deadline := time.Now().Add(time.Minute); ; {
		err := write()
		if _, held := errors.AsType[*os.LinkError](err); !held || ctx.Err() != nil || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func (s *Session) receiveApp(ctx context.Context, key string, service LocalService, d Detail) error {
	job, p := d.Request, service.Program
	progress := Progress{ID: job.ID, WorkerKey: key, Revision: d.Report.Revision}
	report := func(why reason) error {
		var evidence *Evidence
		if why.status() == "completed" {
			evidence = &Evidence{Inputs: job.Inputs}
		}
		return persist(ctx, func() error {
			r, err := s.report(ctx, progress.because(why), evidence, nil)
			if err == nil {
				progress.Revision = r.Revision
			}
			return err
		})
	}
	answer := func(result AppResult) error {
		return persist(ctx, func() error { return s.writeAppResult(key, d, result) })
	}
	// Any error without a reason leaves the session to the next pass.
	settle := func(err error) error {
		if why, ok := errors.AsType[reason](err); ok {
			return report(why)
		}
		return err
	}
	local := p.appOffer(appPublic(s.folderID, key))
	if job.App == nil || job.App.WorkerPublic != local.PublicKey || !local.accepts(fileNames(job.Inputs)) {
		return report(appMismatch)
	}
	stopping, err := s.stopPending(job)
	if err != nil {
		return err
	}
	if stopping && d.Report.Status != "working" {
		return report(cancelledBeforeOpen)
	}
	if d.Report.Status == "issue" && !d.retryIssue(time.Now()) {
		return nil
	}
	lock, err := lockRunner(filepath.Join(p.directory, appLock))
	if err != nil || lock == nil {
		return err
	}
	defer lock.Close()
	if stopping {
		return report(appStopped)
	}
	if err := s.checkOffered(p); err != nil {
		return settle(err)
	}
	claim := filepath.Join(p.directory, s.folderID+"-"+job.ID+".app.local")
	if _, err := os.Stat(claim); err == nil || job.App.Sequence != 0 {
		return report(appInterrupted)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !service.inputsIndexed(job) {
		return report(waitingInputs)
	}
	dir, err := os.MkdirTemp(p.directory, appPrefix)
	if err != nil {
		return report(storageProblem)
	}
	defer os.RemoveAll(dir)
	workspace, err := s.openProgramWorkspace(dir, p)
	if err != nil {
		return err
	}
	defer workspace.close()
	if err := workspace.stageInputs(ctx, job.Inputs); err != nil {
		return settle(err)
	}
	if err := report(openingApp); err != nil {
		if errors.Is(err, errInputsPending) {
			return report(waitingInputs)
		}
		return err
	}
	if err := s.checkOffered(p); err != nil {
		return settle(err)
	}
	stopping, err = s.stopPending(job)
	if err != nil {
		return err
	}
	if stopping {
		return report(appStopped)
	}
	if err := s.cacheStop(job.ID, key); err != nil {
		return err
	}
	if err := claimExecution(claim); err != nil {
		return err
	}
	live, cancel := context.WithCancelCause(ctx)
	steps := make(chan Job, 1)
	var watching sync.WaitGroup
	watching.Go(func() { s.watchApp(live, cancel, p, job, steps) })
	app := appRuntime{profile: p, dir: dir, authorize: func() error {
		if errors.Is(s.checkOffered(p), programWithdrawn) {
			cancel(programWithdrawn)
			return programWithdrawn
		}
		return nil
	}}
	release := sync.OnceFunc(func() {
		cancel(context.Canceled)
		if app.stdin != nil {
			app.stdin.Close()
		}
		if app.done != nil {
			<-app.done
		}
		watching.Wait()
	})
	defer release()
	// The app and its helpers are gone before the session counts as ended.
	end := func(why reason) error {
		release()
		return report(why)
	}
	ended := func() error {
		if ctx.Err() != nil {
			// The durable claim prevents replay after Syncworking restarts.
			return ctx.Err()
		}
		why := context.Cause(live)
		release()
		if err := s.cancelPendingAppStep(key, job, why); err != nil {
			return err
		}
		return report(asReason(why))
	}
	timeout := time.Duration(p.TimeoutSeconds) * time.Second
	if err := app.start(live); err != nil {
		return end(asReason(err))
	}
	ready := AppResult{Status: "ready", Log: "The app workspace is ready."}
	if app.done != nil {
		startup, stop := context.WithTimeoutCause(live, timeout, openTimedOut)
		ready.Log, err = app.waitReply(startup, 0)
		stop()
		if live.Err() != nil {
			return ended()
		}
		if err != nil {
			return end(asReason(err))
		}
	}
	if live.Err() != nil || app.authorize() != nil {
		return ended()
	}
	if err := answer(ready); err != nil {
		return err
	}
	if err := report(appReady); err != nil {
		return err
	}
	const idleLimit = 15 * time.Minute
	idle := time.NewTimer(idleLimit)
	defer idle.Stop()
	for {
		select {
		case <-live.Done():
			return ended()
		case <-app.done:
			if live.Err() != nil {
				return ended()
			}
			return end(blenderClosed)
		case <-idle.C:
			return end(closedIdle)
		case next := <-steps:
			idle.Stop()
			d.Request = next
			run, stop := context.WithTimeoutCause(live, timeout, scriptTimedOut)
			result, names := app.run(run, next.App.Script)
			if run.Err() == nil && len(names) > 0 {
				result.Outputs, err = workspace.publish(run, s.stepID(job.ID, next.App.Sequence), names)
				if errors.Is(err, programWithdrawn) {
					cancel(err)
				} else if err != nil {
					result.Status, result.Error = "error", publishError(err)
				}
			}
			expired := errors.Is(run.Err(), context.DeadlineExceeded)
			stop()
			// Text-only steps can return private program output too.
			if live.Err() != nil || app.authorize() != nil {
				return ended()
			}
			if expired {
				result.Status, result.Error = "error", scriptTimedOut.note
			}
			if err := answer(result); err != nil {
				return err
			}
			if expired {
				return end(scriptTimedOut)
			}
			if err := report(appStepReturned(next.App.Sequence, result.Status)); err != nil {
				return err
			}
			idle.Reset(idleLimit)
		}
	}
}

func publishError(err error) string {
	if why, ok := errors.AsType[reason](err); ok {
		return why.note
	}
	log.Printf("app result: %v", err)
	return "The receiving PC could not publish the declared result files."
}
