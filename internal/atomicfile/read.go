package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

var ErrTooLarge = errors.New("file exceeds the size limit")

// ReadRegular bounds the read even if the file grows. Reject links and files
// that were replaced between selecting the directory entry and opening it.
func ReadRegular(path string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, _, err := ReadRegularAt(root, filepath.Base(path), limit)
	return data, err
}

// ReadRegularAt returns the identity checked during the read so callers can
// detect a replacement before an update.
func ReadRegularAt(root *os.Root, name string, limit int64) ([]byte, os.FileInfo, error) {
	file, info, err := OpenRegular(root, name)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	if info.Size() > limit {
		return nil, nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, nil, ErrTooLarge
	}
	return data, info, err
}
