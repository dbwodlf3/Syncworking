//go:build !windows

package process

import (
	"errors"
	"os/exec"
	"syscall"
)

func HideWindow(*exec.Cmd) {}

func Exited(pid int) bool {
	return pid > 0 && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
