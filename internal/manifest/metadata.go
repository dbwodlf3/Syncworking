// Package manifest reads and publishes metadata exchanged through a synced project.
package manifest

import (
	"bytes"
	"encoding/json"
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

func Write(target string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return WriteBytes(target, data)
}

// WriteBytes publishes encoded metadata atomically and skips identical files.
func WriteBytes(target string, data []byte) error {
	if info, err := os.Lstat(target); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(data)) {
		if old, err := atomicfile.ReadRegular(target, int64(len(data))); err == nil && bytes.Equal(old, data) {
			return nil
		}
	}
	// Keep the unfinished file outside the synchronized manifest directory.
	return atomicfile.Replace(target, filepath.Dir(filepath.Dir(target)), data)
}
