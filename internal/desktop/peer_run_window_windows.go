//go:build !headless

package desktop

// These methods are for the window only. An agent on this PC holds the token
// of the local API, so nothing there may allow commands of another PC.

func (d *WindowService) AllowPeerCommands(projectID, deviceID string) error {
	return d.allowRuns(projectID, deviceID)
}

func (d *WindowService) WithdrawPeerCommands(projectID, deviceID string) ([]string, error) {
	return d.withdrawPeer(projectID, deviceID)
}

func (d *WindowService) StopPeerCommand(projectID, deviceID string, id int) {
	if deviceID != "" && id != 0 {
		d.lent.stop(projectID, deviceID, id)
	}
}
