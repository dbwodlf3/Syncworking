package atomicfile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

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
	file, err := os.CreateTemp(tempDir, "project-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filename)
}
