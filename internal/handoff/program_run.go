package handoff

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

// A claim survives loss of a report or a restart. An unfinished program
// can have side effects, so a lost execution is never replayed.
type programReceipt struct {
	Inputs  []File
	Outputs []File
}

func (s *Session) receiveProgram(ctx context.Context, key string, service LocalService, d Detail) error {
	p, job := service.Program, d.Request
	progress := Progress{ID: job.ID, WorkerKey: key, Status: d.Report.Status, Revision: d.Report.Revision}
	report := func(status, note string) error {
		progress.Status, progress.Note = status, note
		result, err := s.Report(ctx, progress)
		if err == nil {
			progress.Revision = result.Revision
		}
		return err
	}
	if !p.matchInputs(fileNames(job.Inputs)) || !slices.Equal(p.outputPaths(job.ID), job.OutputPaths) {
		return report("declined", "The files do not match this computer's registered program.")
	}
	if !s.programOffered(p) {
		return report("declined", errProgramWithdrawn.Error())
	}
	// Two Syncworking processes using the same state must not run concurrently
	// or mistake a live execution for an interrupted one.
	lock, err := lockRunner(filepath.Join(p.directory, "runner.local.lock"))
	if err != nil || lock == nil {
		return err
	}
	defer lock.Close()
	claim := filepath.Join(p.directory, s.folderID+"-"+job.ID+".run.local.json")

	complete := func(receipt programReceipt) error {
		if !slices.Equal(receipt.Inputs, job.Inputs) || !slices.Equal(fileNames(receipt.Outputs), job.OutputPaths) || !validArtifactManifest(receipt.Outputs) {
			return report("declined", "The saved program result does not match this request.")
		}
		if progress.Status != "working" {
			if err := report("working", "Recovering the saved program result."); err != nil {
				if errors.Is(err, errInputsPending) {
					return report("issue", waitingInputs)
				}
				return err
			}
		}
		progress.Status, progress.Note = "completed", "The registered program completed on this computer."
		_, err := s.report(ctx, progress, &Evidence{Inputs: receipt.Inputs}, receipt.Outputs)
		if errors.Is(err, errPublishedResult) {
			return report("declined", "The published files no longer match the saved program result. Submit a new request.")
		}
		return err
	}
	var receipt programReceipt
	found, err := manifest.Read(claim, &receipt)
	if found {
		if err != nil {
			return report("declined", "This run was interrupted. Submit a new request to run the program again.")
		}
		return complete(receipt)
	}
	if err != nil {
		return err
	}
	for _, f := range job.Inputs {
		if p.portable && !validPortableInputSize(path.Base(f.Path), f.Bytes) {
			return report("declined", errPortableInputs.Error())
		}
	}
	for _, f := range job.Inputs {
		if service.Indexed == nil || !service.Indexed(f) {
			return report("issue", waitingInputs)
		}
	}
	if err := report("working", "Preparing the registered program on the receiving PC."); err != nil {
		if errors.Is(err, errInputsPending) {
			return report("issue", waitingInputs)
		}
		return err
	}
	workDir, err := os.MkdirTemp(p.directory, "run-")
	if err != nil {
		return report("issue", "The receiving PC could not create a private working directory. Check its storage and reply to retry.")
	}
	defer os.RemoveAll(workDir)
	work, err := os.OpenRoot(workDir)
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
	if !s.programOffered(p) {
		return report("declined", errProgramWithdrawn.Error())
	}
	err = claimExecution(claim)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutSeconds)*time.Second)
	defer cancel()
	if err := p.run(runCtx, work); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if runCtx.Err() != nil {
			return report("declined", "The program exceeded its configured time limit.")
		}
		return report("declined", err.Error())
	}
	current, err := s.detail(job.ID)
	if err != nil {
		return err
	}
	if !s.stillBound() || current.Request.WorkerID != job.WorkerID || current.Request.Service != job.Service ||
		!slices.Equal(current.Request.Inputs, job.Inputs) || !slices.Equal(current.Request.OutputPaths, job.OutputPaths) || current.Report.Revision != progress.Revision {
		return conflict("the handoff changed during program execution")
	}
	outputs, err := s.publishProgramFiles(ctx, p, share, work, job.ID, p.Outputs, buf)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errProgramWithdrawn) {
			return report("declined", err.Error())
		}
		if errors.Is(err, fs.ErrNotExist) {
			return report("declined", "The program exited without writing every declared result file.")
		}
		if errors.Is(err, fs.ErrExist) {
			return report("declined", "The destination for this job already exists. The worker preserved its contents.")
		}
		return errors.Join(report("declined", "The receiving PC could not publish the program's result files."), err)
	}
	receipt = programReceipt{Inputs: job.Inputs, Outputs: outputs}
	if err := atomicfile.WriteJSON(claim, receipt); err != nil {
		return err
	}
	return complete(receipt)
}

func (p *Program) run(ctx context.Context, work *os.Root) error {
	if p.portable {
		return runPortable(ctx, work)
	}
	cmd := exec.CommandContext(ctx, p.Executable, p.Args...)
	cmd.Dir = work.Name()
	process.HideWindow(cmd)
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil {
			return fmt.Errorf("The program exited with code %d.", cmd.ProcessState.ExitCode())
		}
		return errors.New("The receiving PC could not start its configured executable.")
	}
	return nil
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

func stageProgramInputs(ctx context.Context, share, work *os.Root, p *Program, inputs []File, buf []byte) (string, error) {
	for _, expected := range inputs {
		name := path.Base(expected.Path)
		if p.Adapter == "blender" {
			name = "scene.blend"
		}
		observed, err := copyProgramFile(ctx, share, expected.Path, work, name, buf, &expected)
		switch {
		case ctx.Err() != nil:
			return "", ctx.Err()
		case errors.Is(err, fs.ErrInvalid), errors.Is(err, fs.ErrNotExist):
			return waitingInputs, nil
		case err != nil:
			return "The receiving PC could not copy the input. Check its storage and file access, then reply to retry.", nil
		case observed != expected:
			return waitingInputs, nil
		}
	}
	return "", nil
}

func copyProgramFile(ctx context.Context, src *os.Root, name string, dest *os.Root, target string, buf []byte, expected *File) (File, error) {
	out, err := dest.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return File{}, err
	}
	file, err := readFingerprint(ctx, src, name, buf, out, expected)
	return file, errors.Join(err, out.Close())
}

// Publish the whole result directory in one rename on the same filesystem.
// Only file names from the locally registered program are used here.
func (s *Session) publishProgramFiles(ctx context.Context, p *Program, share, work *os.Root, id string, names []string, buf []byte) ([]File, error) {
	if !s.programOffered(p) {
		return nil, errProgramWithdrawn
	}
	if err := share.Mkdir("handoffs", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := share.Lstat("handoffs")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("handoffs is not a directory")
	}
	parent, err := share.OpenRoot("handoffs")
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	opened, err := parent.Stat(".")
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New("the handoffs directory changed")
	}
	if _, err := parent.Lstat(id); err == nil {
		return nil, fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	tmp := ".syncthing." + rand.Text() + ".tmp"
	if err := parent.Mkdir(tmp, 0700); err != nil {
		return nil, err
	}
	defer parent.RemoveAll(tmp)
	var outputs []File
	for _, name := range names {
		file, err := copyProgramFile(ctx, work, name, parent, filepath.Join(tmp, name), buf, nil)
		if err != nil {
			return nil, err
		}
		file.Path = path.Join("handoffs", id, name)
		outputs = append(outputs, file)
	}
	// A profile can be withdrawn while a large result is being staged.
	if !s.programOffered(p) {
		return nil, errProgramWithdrawn
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := parent.Rename(tmp, id); err != nil {
		return nil, err
	}
	if s.Published != nil {
		s.Published(s.root, path.Join("handoffs", id))
	}
	return outputs, nil
}
