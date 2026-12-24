package process

import (
	"os/exec"
	"runtime"
	"syscall"
)

// StartOwned starts cmd and ends it with this process, however this process
// ends. The returned function waits for cmd to exit and then ends the helpers
// it left running. Ending the context of cmd ends all of them too.
func StartOwned(cmd *exec.Cmd) (wait func() error, err error) {
	ownGroup(cmd)
	cmd.SysProcAttr.Pdeathsig = syscall.SIGTERM
	started, exited := make(chan error), make(chan error, 1)
	go func() {
		// The kernel sends the signal when the starting thread exits, so keep
		// that thread for as long as the child runs.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err == nil {
			exited <- waitGroup(cmd)
		}
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	return func() error { return <-exited }, nil
}
