package handoff

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// Keep transfers bound to the same open directories throughout a run or app session.
type programWorkspace struct {
	session     *Session
	program     *Program
	work, share *os.Root
	buffer      []byte
}

func (s *Session) openProgramWorkspace(directory string, p *Program) (*programWorkspace, error) {
	work, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	share, err := os.OpenRoot(s.root)
	if err != nil {
		work.Close()
		return nil, err
	}
	return &programWorkspace{session: s, program: p, work: work, share: share, buffer: make([]byte, 256<<10)}, nil
}

func (w *programWorkspace) close() {
	w.share.Close()
	w.work.Close()
}

func (w *programWorkspace) stageInputs(ctx context.Context, inputs []File) (string, error) {
	for _, expected := range inputs {
		name := path.Base(expected.Path)
		if w.program.Adapter == "blender" {
			name = "scene.blend"
		}
		observed, err := copyProgramFile(ctx, w.share, expected.Path, w.work, name, w.buffer, &expected)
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
func (w *programWorkspace) publish(ctx context.Context, id string, names []string) ([]File, error) {
	if !w.session.programOffered(w.program) {
		return nil, errProgramWithdrawn
	}
	if err := w.share.Mkdir("handoffs", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := w.share.Lstat("handoffs")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("handoffs is not a directory")
	}
	parent, err := w.share.OpenRoot("handoffs")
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
		file, err := copyProgramFile(ctx, w.work, name, parent, filepath.Join(tmp, name), w.buffer, nil)
		if err != nil {
			return nil, err
		}
		file.Path = path.Join("handoffs", id, name)
		outputs = append(outputs, file)
	}
	// A profile can be withdrawn while a large result is being staged.
	if !w.session.programOffered(w.program) {
		return nil, errProgramWithdrawn
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := parent.Rename(tmp, id); err != nil {
		return nil, err
	}
	if w.session.Published != nil {
		w.session.Published(w.session.root, path.Join("handoffs", id))
	}
	return outputs, nil
}
