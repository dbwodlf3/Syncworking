//go:build !windows

package process

import (
	"os/exec"
	"syscall"
	"time"
)

// ownGroup puts cmd and the helpers it starts into a process group of their own.
func ownGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = new(syscall.SysProcAttr)
	}
	cmd.SysProcAttr.Setpgid = true
	if cmd.Cancel != nil {
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	}
}

// waitGroup waits for cmd and then ends the helpers it left running.
func waitGroup(cmd *exec.Cmd) error {
	err := cmd.Wait()
	for deadline := time.Now().Add(endLimit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) != nil {
			break
		}
	}
	return err
}
