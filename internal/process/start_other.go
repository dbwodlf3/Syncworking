//go:build !windows && !linux

package process

import "os/exec"

// StartOwned starts cmd. The returned function waits for cmd to exit and then
// ends the helpers it left running. This system has no way to end them with a
// crashed parent.
func StartOwned(cmd *exec.Cmd) (wait func() error, err error) {
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() error { return waitGroup(cmd) }, nil
}
