package process

import (
	"os"

	"golang.org/x/sys/windows"
)

// RestoreOutput opens the console of the caller for the outputs that this
// windowed program did not receive. An interactive PowerShell passes such a
// program only the output that it pipes onward.
func RestoreOutput() {
	const parent = ^uintptr(0)
	for _, output := range []**os.File{&os.Stdout, &os.Stderr} {
		if _, err := (*output).Stat(); err == nil {
			continue
		}
		windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole").Call(parent)
		if console, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
			*output = console
		}
	}
}
