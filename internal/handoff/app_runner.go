package handoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	checked := time.Now()
	seen := job.App.Sequence
	unreadable := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !s.stillBound() {
			cancel(errors.New("The receiver unregistered this shared folder."))
			return
		}
		r, err := s.job(job.ID)
		if err == nil && (!s.validAppRequest(r) || !sameAppSession(job, r.Value)) {
			cancel(errors.New("The session's signed request changed unexpectedly."))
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
			cancel(errors.New("The receiver could not read the session controls."))
			return
		}
		unreadable = 0
		if stopping {
			cancel(errAppStopped)
			return
		}
		if time.Since(checked) >= 5*time.Second {
			if !s.programOffered(p) {
				cancel(errProgramWithdrawn)
				return
			}
			checked = time.Now()
		}
		if r.Value.App.Sequence == seen {
			continue
		}
		if r.Value.App.Sequence != seen+1 {
			cancel(errors.New("The app sequence is out of order."))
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

func (s *Session) receiveApp(ctx context.Context, key string, service LocalService, d Detail) error {
	job, p := d.Request, service.Program
	progress := Progress{ID: job.ID, WorkerKey: key, Revision: d.Report.Revision}
	report := func(status, note string) error {
		progress.Status, progress.Note = status, note
		var evidence *Evidence
		if status == "completed" {
			evidence = &Evidence{Inputs: job.Inputs}
		}
		r, err := s.report(ctx, progress, evidence, nil)
		if err == nil {
			progress.Revision = r.Revision
		}
		return err
	}
	local := p.appOffer(appPublic(s.folderID, key))
	if job.App == nil || job.App.WorkerPublic != local.PublicKey || !local.accepts(fileNames(job.Inputs)) {
		return report("declined", "The session does not match this computer's app profile.")
	}
	stopping, err := s.stopPending(job)
	if err != nil {
		return err
	}
	if stopping && d.Report.Status != "working" {
		return report("declined", "The session was cancelled before the app opened.")
	}
	if !s.programOffered(p) {
		return report("declined", errProgramWithdrawn.Error())
	}
	lock, err := lockRunner(filepath.Join(p.directory, "app-runner.local.lock"))
	if err != nil || lock == nil {
		return err
	}
	defer lock.Close()
	if stopping {
		return report("completed", errAppStopped.Error())
	}
	claim := filepath.Join(p.directory, s.folderID+"-"+job.ID+".app.local")
	if _, err := os.Stat(claim); err == nil || job.App.Sequence != 0 {
		return report("declined", "The previous app process ended. Open a new session to continue from a saved file.")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, f := range job.Inputs {
		if service.Indexed == nil || !service.Indexed(f) {
			return report("issue", waitingInputs)
		}
	}
	dir, err := os.MkdirTemp(p.directory, "app-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	work, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer work.Close()
	share, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer share.Close()
	buf := make([]byte, 256<<10)
	if issue, err := stageProgramInputs(ctx, share, work, p, job.Inputs, buf); err != nil {
		return err
	} else if issue != "" {
		return report("issue", issue)
	}
	if err := report("working", "Opening the app on the receiving PC."); err != nil {
		if errors.Is(err, errInputsPending) {
			return report("issue", waitingInputs)
		}
		return err
	}
	if !s.programOffered(p) {
		return report("declined", errProgramWithdrawn.Error())
	}
	stopping, err = s.stopPending(job)
	if err != nil {
		return err
	}
	if stopping {
		return report("completed", errAppStopped.Error())
	}
	if err := claimExecution(claim); err != nil {
		return err
	}
	if err := s.cacheStop(job.ID, key); err != nil {
		return err
	}
	live, cancel := context.WithCancelCause(ctx)
	steps := make(chan Job, 1)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		s.watchApp(live, cancel, p, job, steps)
	}()
	app := appRuntime{profile: p, dir: dir, authorize: func() error {
		if s.programOffered(p) {
			return nil
		}
		cancel(errProgramWithdrawn)
		return errProgramWithdrawn
	}}
	release := sync.OnceFunc(func() {
		cancel(context.Canceled)
		if app.stdin != nil {
			app.stdin.Close()
		}
		if app.done != nil {
			<-app.done
		}
		<-watched
	})
	defer release()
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
		if errors.Is(why, errAppStopped) {
			return report("completed", why.Error())
		}
		return report("declined", publicAppError(why))
	}
	timeout := time.Duration(p.TimeoutSeconds) * time.Second
	if err := app.start(live); err != nil {
		return report("declined", publicAppError(err))
	}
	ready := AppResult{Status: "ready", Log: "The app workspace is ready."}
	if app.done != nil {
		startup, stop := context.WithTimeout(live, timeout)
		ready.Log, err = app.waitReply(startup, 0)
		stop()
		if live.Err() != nil {
			return ended()
		}
		if err != nil {
			return report("declined", publicAppError(err))
		}
	}
	if live.Err() != nil || app.authorize() != nil {
		return ended()
	}
	if err := s.writeAppResult(key, d, ready); err != nil {
		return err
	}
	if err := report("working", "The app is ready for scripts."); err != nil {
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
			return report("declined", "Blender closed before the session was stopped.")
		case <-idle.C:
			return report("declined", "The app session closed after 15 minutes without a script.")
		case next := <-steps:
			idle.Stop()
			d.Request = next
			run, stop := context.WithTimeout(live, timeout)
			result, names := app.run(run, next.App.Script)
			if run.Err() == nil && len(names) > 0 {
				result.Outputs, err = s.publishProgramFiles(run, p, share, work, s.stepID(job.ID, next.App.Sequence), names, buf)
				if errors.Is(err, errProgramWithdrawn) {
					cancel(err)
				} else if err != nil {
					result.Status, result.Error = "error", "The receiving PC could not publish the declared result files."
				}
			}
			expired := errors.Is(run.Err(), context.DeadlineExceeded)
			stop()
			// Text-only steps can return private program output too.
			if live.Err() != nil || app.authorize() != nil {
				return ended()
			}
			if expired {
				result.Status, result.Error = "error", "The script exceeded the receiving PC's time limit."
			}
			if err := s.writeAppResult(key, d, result); err != nil {
				return err
			}
			if expired {
				release()
				return report("declined", result.Error)
			}
			if err := report("working", fmt.Sprintf("App step %d returned %s.", next.App.Sequence, result.Status)); err != nil {
				return err
			}
			idle.Reset(idleLimit)
		}
	}
}
