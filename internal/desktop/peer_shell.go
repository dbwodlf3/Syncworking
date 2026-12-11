//go:build !headless

package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"golang.org/x/crypto/ssh"
)

func (d *WindowService) shellArgsForPeer(projectID, deviceID string, options PeerShellOptions) ([]string, error) {
	host, err := d.sshPeer(projectID, "", deviceID)
	if err != nil {
		return nil, err
	}
	if options.Paired {
		args, _, err := host.pairedArgs(true, options.PowerShell)
		return args, err
	}
	return peerSSHArgs(host.address, deviceID, options)
}

// OpenPeerShell opens the OS terminal. SSH owns host verification, authentication and terminal I/O.
func (d *WindowService) OpenPeerShell(projectID, deviceID string, options PeerShellOptions) error {
	args, err := d.shellArgsForPeer(projectID, deviceID, options)
	if err != nil {
		return err
	}
	d.remoteSetupMu.Lock()
	installed, err := ensureSSHClient()
	d.remoteSetupMu.Unlock()
	if err != nil {
		return err
	}
	if installed {
		// Installing a Windows feature can outlast the original LAN connection.
		args, err = d.shellArgsForPeer(projectID, deviceID, options)
		if err != nil {
			return err
		}
	}
	return openSSHTerminal(args)
}

// PeerShellCommand is the same connection for a user working in their own PowerShell terminal.
func (d *WindowService) PeerShellCommand(projectID, deviceID string, options PeerShellOptions) (string, error) {
	args, err := d.shellArgsForPeer(projectID, deviceID, options)
	if err != nil {
		return "", err
	}
	return powerShellSSHCommand(args), nil
}

func powerShellSSHCommand(args []string) string {
	// Resolve the same Windows client in the destination terminal, independently of its PATH and aliases.
	parts := []string{`& ([IO.Path]::Combine([Environment]::SystemDirectory, 'OpenSSH', 'ssh.exe'))`}
	for _, arg := range args {
		if strings.ContainsAny(arg, " \t\r\n$\"'`&|;(){}[]@#,<>") {
			arg = "'" + strings.ReplaceAll(arg, "'", "''") + "'"
		}
		parts = append(parts, arg)
	}
	return strings.Join(parts, " ")
}

func (d *WindowService) RequestPeerSSH(projectID, deviceID string, existing, renew bool) error {
	var identity string
	if existing {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dialog := d.native.Dialog.OpenFile().CanChooseDirectories(false).CanChooseFiles(true).
			SetDirectory(filepath.Join(home, ".ssh")).AddFilter("OpenSSH (*.pub)", "*.pub")
		path, err := dialog.PromptForSingleSelection()
		if (err != nil && err.Error() == "cancelled by user") || (path == "" && err == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		identity, err = d.selectedSSHIdentity(path)
		if err != nil {
			return err
		}
	}
	return d.requestPeerSSH(projectID, "", deviceID, identity, renew)
}

type SSHApprovalPreview struct {
	RequestID        string `json:"request_id"`
	Fingerprint      string `json:"fingerprint"`
	Account          string `json:"account"`
	ExistingOnly     bool   `json:"existing_only"`
	AutoMatch        bool   `json:"auto_match"`
	ExistingSelected bool   `json:"existing_selected"`
}

func (d *WindowService) PeerSSHApproval(projectID, deviceID string) (*SSHApprovalPreview, error) {
	host, err := d.sshPeer(projectID, "", deviceID)
	if err != nil {
		return nil, err
	}
	r, err := host.pendingRequest()
	if err != nil || r == nil {
		return nil, err
	}
	account, err := localSSHAccount()
	if err != nil {
		return nil, err
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(r.PublicKey))
	if err != nil {
		return nil, err
	}
	return &SSHApprovalPreview{RequestID: r.id(), Fingerprint: ssh.FingerprintSHA256(key), Account: account.login, ExistingOnly: account.administrator, AutoMatch: !r.Existing && len(r.Hints) > 0, ExistingSelected: r.Existing}, nil
}

func (d *WindowService) RevokePeerSSH(projectID, deviceID string) error {
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return err
	}
	return d.withdrawSSH(entry, deviceID)
}

func (d *WindowService) ApprovePeerSSH(projectID, deviceID, requestID string, alreadyAuthorized bool) error {
	host, err := d.sshPeer(projectID, "", deviceID)
	if err != nil {
		return err
	}
	r, err := host.reviewRequest(requestID)
	if err != nil {
		return err
	}
	if host.localPort == 0 {
		if _, err := d.SetupSSHServer(); err != nil {
			return err
		}
	}
	// The UAC prompt can outlive a connection or a replacement request.
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	host, err = d.sshPeer(projectID, "", deviceID)
	if err != nil {
		return err
	}
	r, err = host.reviewRequest(r.id())
	if err != nil {
		return err
	}
	return d.approveSSHRequest(host, *r, alreadyAuthorized)
}

func (d *WindowService) CheckPeerSSH(projectID, deviceID string) (PeerSSHStatus, error) {
	return d.checkPeerSSH(context.Background(), projectID, "", deviceID)
}

func (d *WindowService) SetupSSHServer() (uint16, error) {
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	port, err := configureOpenSSH(false)
	if err != nil {
		return 0, err
	}
	return port, atomicfile.WriteJSON(filepath.Join(d.root, sshHostPortFile), port)
}
