package handoff

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

// programWorkspace is the private directory of a run or app session. It stays
// open throughout. Each transfer opens the shared folder anew, because its drive
// can be away for a while in the meantime.
type programWorkspace struct {
	revoked func() bool
	session *Session
	program *Program
	work    *os.Root
	buffer  []byte
}

func (s *Session) openProgramWorkspace(directory string, p *Program) (*programWorkspace, error) {
	work, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	return &programWorkspace{session: s, program: p, work: work, buffer: make([]byte, 256<<10)}, nil
}

func (w *programWorkspace) close() { w.work.Close() }

// stageInputs returns a reason if the job has to wait for files or storage.
func (w *programWorkspace) stageInputs(ctx context.Context, inputs []File) error {
	share, err := os.OpenRoot(w.session.root)
	if err != nil {
		return err
	}
	defer share.Close()
	for _, expected := range inputs {
		name := path.Base(expected.Path)
		if w.program.Adapter == "blender" {
			name = "scene.blend"
		}
		observed, err := copyProgramFile(ctx, share, expected.Path, w.work, name, w.buffer, &expected, false)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, fs.ErrInvalid), errors.Is(err, fs.ErrNotExist):
			return waitingInputs
		case err != nil:
			return storageProblem
		case observed != expected:
			return waitingInputs
		}
	}
	return nil
}

func copyProgramFile(ctx context.Context, src *os.Root, name string, dest *os.Root, target string, buf []byte, expected *File, flush bool) (File, error) {
	out, err := dest.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return File{}, err
	}
	file, err := readFingerprint(ctx, src, name, buf, out, expected)
	if err == nil && flush {
		err = atomicfile.Flush(out)
	}
	return file, errors.Join(err, out.Close())
}

// flush puts a finished result on the disk. The receipt that follows calls it
// complete, also after a power failure.
func (w *programWorkspace) flush(names []string) {
	for _, name := range names {
		if info, err := w.work.Lstat(name); err != nil || !info.Mode().IsRegular() {
			continue // Publishing tells which result is missing.
		}
		file, err := w.work.OpenFile(name, os.O_RDWR, 0)
		if err == nil {
			err = errors.Join(atomicfile.Flush(file), file.Close())
		}
		if err != nil {
			log.Printf("compute result %s: %v", name, err) // It may be read-only.
		}
	}
}

// Publish the whole result directory in one rename on the same filesystem.
// Only file names from the locally registered program are used here. A returned
// reason is final. The caller can try again after any other error.
func (w *programWorkspace) publish(ctx context.Context, id string, names []string) ([]File, error) {
	if w.withdrawn() {
		return nil, programWithdrawn
	}
	for _, name := range names {
		if info, err := w.work.Lstat(name); errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
			return nil, missingOutput(name)
		}
	}
	share, err := os.OpenRoot(w.session.root)
	if err != nil {
		return nil, err
	}
	defer share.Close()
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
		return w.published(ctx, parent, id, names)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	tmp := id + stagingSuffix
	if err := parent.RemoveAll(tmp); err != nil {
		return nil, err
	}
	if err := parent.Mkdir(tmp, 0700); err != nil {
		return nil, err
	}
	defer parent.RemoveAll(tmp)
	var outputs []File
	for _, name := range names {
		// The private copy is deleted once the result is published.
		file, err := copyProgramFile(ctx, w.work, name, parent, filepath.Join(tmp, name), w.buffer, nil, true)
		if err != nil {
			return nil, err
		}
		file.Path = path.Join("handoffs", id, name)
		outputs = append(outputs, file)
	}
	// A profile can be withdrawn while a large result is being staged.
	if w.withdrawn() {
		return nil, programWithdrawn
	}
	if err := renameNewDirectory(ctx, parent, tmp, id); err != nil {
		return nil, err
	}
	atomicfile.FlushDirectory(filepath.Join(w.session.root, "handoffs"))
	if w.session.Published != nil {
		w.session.Published(w.session.root, path.Join("handoffs", id))
	}
	return outputs, nil
}

// The sync rules keep a directory with this ending on its PC, so no peer sees a
// result that is still being copied. The names that Syncthing reserves for its
// own unfinished files would not do, because they cover no directory contents.
const stagingSuffix = ".local"

// The work was allowed when it started. Discard its result only if the program
// is certainly not offered any more.
func (w *programWorkspace) withdrawn() bool {
	if w.revoked != nil {
		return w.revoked()
	}
	return errors.Is(w.session.checkOffered(w.program), programWithdrawn)
}

// published accepts an existing destination that holds this result. An earlier
// attempt can have ended right after the rename.
func (w *programWorkspace) published(ctx context.Context, parent *os.Root, id string, names []string) ([]File, error) {
	var outputs []File
	for _, name := range names {
		result, err := readFingerprint(ctx, w.work, name, w.buffer, nil, nil)
		if err != nil {
			return nil, err
		}
		existing, err := readFingerprint(ctx, parent, path.Join(id, name), w.buffer, nil, nil)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrInvalid),
			err == nil && (existing.Bytes != result.Bytes || existing.SHA256 != result.SHA256):
			return nil, resultExists
		case err != nil:
			return nil, err // Another program can keep the file to itself for a while.
		}
		result.Path = path.Join("handoffs", id, name)
		outputs = append(outputs, result)
	}
	return outputs, nil
}

// Virus scanners and indexers open new files for a moment, and Windows refuses
// to rename a directory while one of its files is open.
func renameNewDirectory(ctx context.Context, parent *os.Root, from, to string) error {
	for deadline := time.Now().Add(10 * time.Second); ; {
		err := parent.Rename(from, to)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
