// Package manifest reads and publishes metadata exchanged through a synced project.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

const MaxRecordBytes = 32 << 10

func Read(path string, value any) (bool, error) {
	data, err := atomicfile.ReadRegular(path, MaxRecordBytes)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(data, value)
}

// ReadIntact reports a record with unusable contents as missing. A power cut can
// leave such a file, and trying again does not help as it does after an I/O error.
func ReadIntact[T any](path string) (value T, found bool, err error) {
	value, found, err = ReadIntactUpTo[T](path, MaxRecordBytes)
	if errors.Is(err, atomicfile.ErrTooLarge) {
		err = nil
	}
	return value, found, err
}

// ReadIntactUpTo is for a file of this PC that grows with the project. One that
// exceeds the limit is an error.
func ReadIntactUpTo[T any](path string, limit int64) (value T, found bool, err error) {
	data, err := atomicfile.ReadRegular(path, limit)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
		return value, false, nil
	}
	if err != nil {
		return value, false, err
	}
	// Unmarshalling JSON null into a struct silently leaves its zero value.
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) || json.Unmarshal(data, &value) != nil {
		var none T
		return none, false, nil
	}
	return value, true, nil
}

func Write(target string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return WriteBytes(target, data)
}

// WriteBytes publishes encoded metadata atomically and skips identical files.
func WriteBytes(target string, data []byte) error {
	return publish(target, data, atomicfile.Replace)
}

// WriteVerified does not wait for the disk. It is for files that their readers
// compare with a hash, because a power failure can damage the latest ones.
func WriteVerified(target string, data []byte) error {
	return publish(target, data, atomicfile.ReplaceUnflushed)
}

func publish(target string, data []byte, replace func(filename, tempDir string, data []byte) error) error {
	if info, err := os.Lstat(target); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
		if old, err := atomicfile.ReadRegular(target, int64(len(data))); err == nil && bytes.Equal(old, data) {
			return nil
		}
	}
	// Keep the unfinished file outside the synchronized manifest directory.
	return replace(target, filepath.Dir(filepath.Dir(target)), data)
}
