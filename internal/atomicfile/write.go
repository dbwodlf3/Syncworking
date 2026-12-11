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
	return write(filename, tempDir, data, os.Rename)
}

// Create publishes a complete private file only if its name is still free.
// Callers can read the winning file when another process created it first.
func Create(filename string, data []byte) error {
	return write(filename, filepath.Dir(filename), data, publishNew)
}

func write(filename, tempDir string, data []byte, publish func(string, string) error) error {
	file, err := os.CreateTemp(tempDir, "project-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return publish(file.Name(), filename)
}
