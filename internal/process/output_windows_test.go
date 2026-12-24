package process

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestMissingOutputGoesToTheConsoleOfTheCaller(t *testing.T) {
	const stage = "SYNCWORKING_TEST_CONSOLE"
	switch os.Getenv(stage) {
	case "program":
		RestoreOutput()
		fmt.Println("result")
		fmt.Fprintln(os.Stderr, "reason")
		os.Exit(0)
	case "caller":
		os.Setenv(stage, "program")
		for _, stdout := range []uintptr{0, os.Stdout.Fd()} {
			pid, _, err := syscall.StartProcess(os.Args[0], os.Args, &syscall.ProcAttr{
				Env: os.Environ(), Files: []uintptr{0, stdout, 0}, Sys: &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS},
			})
			if err != nil {
				t.Fatal(err)
			}
			program, err := os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := program.Wait(); err != nil {
				t.Fatal(err)
			}
		}
		console, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		var text [400]uint16
		var n uint32
		read := windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleOutputCharacterW")
		read.Call(console.Fd(), uintptr(unsafe.Pointer(&text)), uintptr(len(text)), 0, uintptr(unsafe.Pointer(&n)))
		fmt.Println("console:", windows.UTF16ToString(text[:n]))
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMissingOutputGoesToTheConsoleOfTheCaller$")
	cmd.Env = append(os.Environ(), stage+"=caller")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_CONSOLE}
	out, err := cmd.CombinedOutput()
	if got := strings.Join(strings.Fields(string(out)), " "); err != nil || got != "result console: result reason reason" {
		t.Fatalf("%q %v", got, err)
	}
}
