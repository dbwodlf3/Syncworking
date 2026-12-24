//go:build !windows && !headless

package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// openPath opens a document or folder with its usual app.
func openPath(path string) error {
	if runtime.GOOS == "darwin" {
		// A folder can have the name of an app. Finder only selects it then.
		if info, err := os.Stat(path); err == nil && info.IsDir() && filepath.Ext(path) != "" {
			return showInFolder(path)
		}
		return startAndForget("open", path)
	}
	return startAndForget("xdg-open", path)
}

// showInFolder opens the file manager with the file selected where possible.
func showInFolder(path string) error {
	if runtime.GOOS == "darwin" {
		return startAndForget("open", "-R", path)
	}
	return startAndForget("xdg-open", filepath.Dir(path))
}

func startAndForget(name string, args ...string) error {
	command := exec.Command(name, args...)
	if err := command.Start(); err != nil {
		return err
	}
	go command.Wait()
	return nil
}
