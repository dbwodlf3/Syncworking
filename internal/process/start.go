package process

import (
	"errors"
	"os/exec"
	"time"
)

// Ended processes release their files after a moment.
const endLimit = 5 * time.Second

// RunOwned runs cmd and returns when it and every helper it started have
// ended. A helper that still held an output pipe does not turn a successful
// exit into a failure.
func RunOwned(cmd *exec.Cmd) error {
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 2 * time.Second
	}
	wait, err := StartOwned(cmd)
	if err != nil {
		return err
	}
	if err := wait(); !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	return nil
}
