package handoff

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

// A claim survives loss of a report or a restart. It is empty while the
// program runs. An unfinished program can have side effects, so a lost
// execution is never replayed. After the run the claim names the inputs, and
// also the outputs once they are published. Until then the private directory
// of the run holds the only copy of the result.
type programReceipt struct {
	Inputs  []File
	Outputs []File
}

// Receipts that could not be saved, by the path of their claim. The claim alone
// looks like an interrupted run, and the result would be deleted.
var unsavedReceipts sync.Map

const (
	programLock, appLock = "runner.local.lock", "app-runner.local.lock"
	runPrefix, appPrefix = "run-", "app-"
	runClaimSuffix       = ".run.local.json"
)

// programRun takes one job from its persisted state to a result.
type programRun struct {
	*Session
	program    *Program
	job        Job
	progress   Progress
	dir, claim string
}

func (s *Session) receiveProgram(ctx context.Context, key string, service LocalService, d Detail) error {
	p, job := service.Program, d.Request
	r := &programRun{Session: s, program: p, job: job,
		progress: Progress{ID: job.ID, WorkerKey: key, Status: d.Report.Status, Revision: d.Report.Revision, observedReply: &job.ReplyRevision},
		dir:      filepath.Join(p.directory, runPrefix+job.ID), claim: filepath.Join(p.directory, s.folderID+"-"+job.ID+runClaimSuffix)}
	if !p.matchInputs(fileNames(job.Inputs)) || !slices.Equal(p.outputPaths(job.ID), job.OutputPaths) {
		return r.report(ctx, programMismatch)
	}
	// Two Syncworking processes using the same state must not run concurrently
	// or mistake a live execution for an interrupted one.
	lock, err := lockRunner(filepath.Join(p.directory, programLock))
	if err != nil || lock == nil {
		return err
	}
	defer lock.Close()
	if err := s.checkOffered(p); err != nil {
		return r.settle(ctx, err)
	}
	receipt, found, err := r.receipt()
	switch {
	case found && err != nil:
		return r.settle(ctx, runInterrupted)
	case err != nil:
		return err
	case found:
		return r.finish(ctx, receipt)
	}
	for _, f := range job.Inputs {
		if p.portable && !validPortableInputSize(path.Base(f.Path), f.Bytes) {
			return r.report(ctx, portableTooLarge)
		}
	}
	if !service.inputsIndexed(job) {
		return r.report(ctx, waitingInputs)
	}
	if err := r.report(ctx, preparingProgram); err != nil {
		if errors.Is(err, errInputsPending) {
			return r.report(ctx, waitingInputs)
		}
		return err
	}
	if err := r.execute(ctx); err != nil {
		os.RemoveAll(r.dir)
		return r.settle(ctx, err)
	}
	receipt = programReceipt{Inputs: job.Inputs}
	r.save(receipt)
	return r.finish(ctx, receipt)
}

func (r *programRun) report(ctx context.Context, why reason) error {
	result, err := r.Report(ctx, r.progress.because(why))
	if err == nil {
		r.progress.Status, r.progress.Revision = result.Status, result.Revision
	}
	return err
}

// settle ends this attempt with a reason. Any other error leaves the job and
// an unpublished result to the next pass.
func (r *programRun) settle(ctx context.Context, err error) error {
	why, ok := errors.AsType[reason](err)
	if !ok {
		return err
	}
	os.RemoveAll(r.dir)
	return r.report(ctx, why)
}

func (r *programRun) receipt() (receipt programReceipt, found bool, err error) {
	if unsaved, ok := unsavedReceipts.Load(r.claim); ok {
		receipt = unsaved.(programReceipt)
		r.save(receipt)
		return receipt, true, nil
	}
	found, err = manifest.Read(r.claim, &receipt)
	return receipt, found, err
}

// Only a restart or a lost report needs the saved receipt.
func (r *programRun) save(receipt programReceipt) {
	if err := atomicfile.WriteJSON(r.claim, receipt); err != nil {
		log.Printf("compute receipt: %v", err)
		unsavedReceipts.Store(r.claim, receipt)
	} else {
		unsavedReceipts.Delete(r.claim)
	}
}

// execute copies the inputs to a private directory and runs the program there.
func (r *programRun) execute(ctx context.Context) error {
	if errors.Join(os.RemoveAll(r.dir), os.Mkdir(r.dir, 0700)) != nil {
		return storageProblem
	}
	workspace, err := r.openProgramWorkspace(r.dir, r.program)
	if err != nil {
		return err
	}
	defer workspace.close()
	if err := workspace.stageInputs(ctx, r.job.Inputs); err != nil {
		return err
	}
	if err := r.checkOffered(r.program); err != nil {
		return err
	}
	if err := r.report(ctx, runningProgram); err != nil {
		return err
	}
	if err := claimExecution(r.claim); err != nil {
		return err
	}
	live, cancel := context.WithCancelCause(ctx)
	var watching sync.WaitGroup
	watching.Go(func() { r.watch(live, cancel) })
	defer func() { cancel(nil); watching.Wait() }()
	limited, stop := context.WithTimeoutCause(live, time.Duration(r.program.TimeoutSeconds)*time.Second, programTimedOut)
	defer stop()
	if err := r.program.run(limited, workspace.work); err != nil {
		return err
	}
	workspace.flush(r.program.Outputs)
	return nil
}

// watch ends a running program that was cancelled or withdrawn.
func (r *programRun) watch(ctx context.Context, cancel context.CancelCauseFunc) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if d, err := r.detail(r.job.ID); err == nil && terminalReport(d.Report.Status) {
			cancel(d.reason())
			return
		}
		if n%10 == 0 && errors.Is(r.checkOffered(r.program), programWithdrawn) {
			cancel(programWithdrawn)
			return
		}
	}
}

// finish publishes the result of a finished run and completes the request.
func (r *programRun) finish(ctx context.Context, receipt programReceipt) error {
	current, err := r.detail(r.job.ID)
	if err != nil {
		return err
	}
	if terminalReport(current.Report.Status) {
		return r.settle(ctx, current.reason())
	}
	if current.Request.WorkerID != r.job.WorkerID || current.Request.Service != r.job.Service || current.Report.Revision != r.progress.Revision {
		return conflict("the handoff changed during program execution")
	}
	if !slices.Equal(receipt.Inputs, current.Request.Inputs) || !slices.Equal(current.Request.OutputPaths, r.job.OutputPaths) {
		return r.settle(ctx, resultChanged)
	}
	if receipt.Outputs == nil {
		if receipt.Outputs, err = r.publish(ctx); err != nil {
			if _, final := errors.AsType[reason](err); !final && ctx.Err() == nil {
				err = errors.Join(err, r.report(ctx, publishingResult))
			}
			return r.settle(ctx, err)
		}
		r.save(receipt)
	}
	if !slices.Equal(fileNames(receipt.Outputs), r.job.OutputPaths) || !validArtifactManifest(receipt.Outputs) {
		return r.settle(ctx, resultChanged)
	}
	// The report can be lost while the receipt is not.
	if r.progress.Status != "working" {
		if err := r.report(ctx, publishingResult); err != nil {
			if errors.Is(err, errInputsPending) {
				return r.report(ctx, waitingInputs)
			}
			return err
		}
	}
	_, err = r.Session.report(ctx, r.progress.because(programCompleted), &Evidence{Inputs: receipt.Inputs}, receipt.Outputs)
	if errors.Is(err, errPublishedResult) {
		return r.settle(ctx, resultChanged)
	}
	if err == nil {
		os.RemoveAll(r.dir)
	}
	return err
}

func (r *programRun) publish(ctx context.Context) ([]File, error) {
	workspace, err := r.openProgramWorkspace(r.dir, r.program)
	if errors.Is(err, os.ErrNotExist) {
		return nil, runInterrupted
	}
	if err != nil {
		return nil, err
	}
	defer workspace.close()
	return workspace.publish(ctx, r.job.ID, r.program.Outputs)
}

func (p *Program) run(ctx context.Context, work *os.Root) error {
	if p.portable {
		return runPortable(ctx, work)
	}
	cmd := exec.CommandContext(ctx, p.Executable, p.Args...)
	cmd.Dir = work.Name()
	process.HideWindow(cmd)
	var output appLog
	cmd.Stdout, cmd.Stderr = &output, &output
	err := process.RunOwned(cmd)
	if err == nil {
		return nil
	}
	log.Printf("compute program %s: %v\n%s", p.Name, err, output.String())
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case cmd.ProcessState == nil:
		return startFailed
	}
	return exitedWith(cmd.ProcessState.ExitCode())
}

// A nil lock means a different receiver already owns this execution lane.
func lockRunner(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if locked, err := process.TryLock(file); err != nil || !locked {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func claimExecution(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return file.Close()
}
