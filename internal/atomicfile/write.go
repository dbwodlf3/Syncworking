package atomicfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// ErrChanged means that a file no longer holds what its caller has read.
var ErrChanged = errors.New("the file has changed since it was read")

func WriteJSON(filename string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return Replace(filename, filepath.Dir(filename), data)
}

// Replace stages data in tempDir before renaming it to filename. Synced metadata
// uses a staging directory outside the shared folder on the same filesystem.
func Replace(filename, tempDir string, data []byte) error {
	return write(filename, tempDir, data, true, os.Rename)
}

// Exchange replaces a file that still holds what the caller has read. It leaves
// one that somebody has saved since then and returns ErrChanged.
func Exchange(filename, tempDir string, known, data []byte) error {
	return write(filename, tempDir, data, true, renameOver(known))
}

// renameOver looks at the file right before the rename, also after a wait for a
// program that has it open.
func renameOver(known []byte) func(string, string) error {
	return func(staged, name string) error {
		current, err := ReadRegular(name, int64(len(known)))
		if errors.Is(err, ErrTooLarge) || errors.Is(err, fs.ErrInvalid) || err == nil && !bytes.Equal(current, known) {
			return ErrChanged
		}
		if err != nil {
			return err
		}
		return os.Rename(staged, name)
	}
}

// ReplaceUnflushed saves time when it writes many files. A power failure can
// damage the latest ones, so readers must verify them and do without them.
func ReplaceUnflushed(filename, tempDir string, data []byte) error {
	return write(filename, tempDir, data, false, os.Rename)
}

// Create publishes a complete private file only if its name is still free.
// Callers can read the winning file when another process created it first.
func Create(filename string, data []byte) error {
	return write(filename, filepath.Dir(filename), data, true, publishNew)
}

// Link makes name a second name of target, in place of a file that still holds
// what the caller has read.
func Link(target, name string, known []byte) error {
	return write(name, filepath.Dir(name), nil, false, func(staged, name string) error {
		// The staged file only found a free name.
		if err := os.Remove(staged); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Link(target, staged); err != nil {
			return err
		}
		return renameOver(known)(staged, name)
	})
}

// Flush waits until the content of a new file is on the disk. The name that it
// gets next can arrive there first otherwise.
func Flush(file *os.File) error {
	if err := file.Sync(); !cannotFlush(err) {
		return err
	}
	return nil
}

func write(filename, tempDir string, data []byte, flush bool, publish func(string, string) error) error {
	file, err := os.CreateTemp(tempDir, "project-*.tmp")
	if err != nil {
		return err
	}
	return writeStaged(file, filename, data, flush, publish)
}

func writeStaged(file *os.File, filename string, data []byte, flush bool, publish func(string, string) error) error {
	defer os.Remove(file.Name())
	_, err := file.Write(data)
	if err == nil && flush {
		err = Flush(file)
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	for wait := time.Millisecond; ; wait *= 2 {
		if err = publish(file.Name(), filename); err == nil || !inUse(err) || wait > time.Second/2 {
			break
		}
		time.Sleep(wait)
	}
	if err == nil && flush {
		FlushDirectory(filepath.Dir(filename))
	}
	return err
}
