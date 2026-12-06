// Package manifest reads and publishes metadata exchanged through a synced project.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

const MaxRecordBytes = 32 << 10

func Read(path string, value any) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxRecordBytes {
		return false, errors.New("동기화된 프로젝트 정보가 일치하지 않습니다")
	}
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	return true, json.NewDecoder(io.LimitReader(file, MaxRecordBytes)).Decode(value)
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
		if old, err := os.ReadFile(target); err == nil && bytes.Equal(old, data) {
			return nil
		}
	}
	// Keep the unfinished file outside the synchronized manifest directory.
	return atomicfile.Replace(target, filepath.Dir(filepath.Dir(target)), data)
}
