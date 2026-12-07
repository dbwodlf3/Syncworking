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
	var data []byte
	if err == nil {
		data, err = readRegular(path, info, MaxRecordBytes)
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(data, value)
}

var errRecordChanged = errors.New("동기화된 프로젝트 정보가 일치하지 않습니다")

func readRegular(path string, info os.FileInfo, limit int64) ([]byte, error) {
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errRecordChanged
	}
	file, err := os.OpenInRoot(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Size() > limit {
		return nil, errRecordChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, errRecordChanged
	}
	return data, err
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
		if old, err := readRegular(target, info, int64(len(data))); err == nil && bytes.Equal(old, data) {
			return nil
		}
	}
	// Keep the unfinished file outside the synchronized manifest directory.
	return atomicfile.Replace(target, filepath.Dir(filepath.Dir(target)), data)
}
