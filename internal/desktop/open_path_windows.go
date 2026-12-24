//go:build !headless

package desktop

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// openPath opens a document or folder with its usual app. ShellExecute looks for
// a program first, so for the folder Game it can start the Game.exe beside it.
func openPath(path string) error {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return explorer(`"` + path + `"`)
	}
	return shellExecute(path, "", "")
}

// showInFolder opens the file manager with the file selected.
func showInFolder(path string) error {
	return explorer(`/select,"` + path + `"`)
}

// explorer splits its command line at a comma, except in quotation marks.
func explorer(arguments string) error {
	command := exec.Command("explorer.exe")
	command.SysProcAttr = &syscall.SysProcAttr{CmdLine: "explorer.exe " + arguments}
	if err := command.Start(); err != nil {
		return err
	}
	// Explorer reports failure even after it opened the window.
	go command.Wait()
	return nil
}

func shellExecute(file, parameters, directory string) error {
	var values [3]*uint16
	for i, text := range []string{file, parameters, directory} {
		if text == "" {
			continue
		}
		var err error
		if values[i], err = windows.UTF16PtrFromString(text); err != nil {
			return err
		}
	}
	return windows.ShellExecute(0, nil, values[0], values[1], values[2], windows.SW_SHOWNORMAL)
}
