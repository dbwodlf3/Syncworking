package atomicfile

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// OpenRegular opens a slash-separated file name below root. Pin and verify
// each directory before descending so a link cannot redirect the lookup.
func OpenRegular(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	if _, err := filepath.Localize(name); err != nil || name == "." {
		return nil, nil, fs.ErrInvalid
	}
	parent := root
	defer func() {
		if parent != root {
			parent.Close()
		}
	}()
	for {
		part, tail, nested := strings.Cut(name, "/")
		entry, err := parent.Lstat(part)
		if err != nil {
			return nil, nil, err
		}
		if !nested {
			if !entry.Mode().IsRegular() {
				return nil, nil, fs.ErrInvalid
			}
			// A FIFO substituted after Lstat must not block a reader on Unix.
			f, err := parent.OpenFile(part, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				return nil, nil, err
			}
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() || !os.SameFile(entry, info) {
				f.Close()
				return nil, nil, fs.ErrInvalid
			}
			return f, info, nil
		}
		if !entry.IsDir() || entry.Mode()&fs.ModeSymlink != 0 {
			return nil, nil, fs.ErrInvalid
		}
		child, err := parent.OpenRoot(part)
		if err != nil {
			return nil, nil, err
		}
		if parent != root {
			parent.Close()
		}
		parent = child
		info, err := child.Stat(".")
		if err != nil || !os.SameFile(entry, info) {
			return nil, nil, fs.ErrInvalid
		}
		name = tail
	}
}
