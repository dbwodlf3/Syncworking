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
	installed, err := d.installSSHClient()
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
	return openSSHTerminal(args, options.KeepOpen)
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

// RequestPeerSSH returns the result of requestPeerSSH, or nothing if the person
// chose no key.
func (d *WindowService) RequestPeerSSH(projectID, deviceID string, existing, renew bool) (string, error) {
	var identity string
	if existing {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dialog := d.picker().CanChooseDirectories(false).CanChooseFiles(true).
			SetDirectory(filepath.Join(home, ".ssh")).AddFilter("OpenSSH (*.pub)", "*.pub")
		path, err := pickPath(dialog)
		if err != nil || path == "" {
			return "", err
		}
		identity, err = d.selectedSSHIdentity(path)
		if err != nil {
			return "", err
		}
	}
	return d.requestPeerSSH(context.Background(), projectID, "", deviceID, identity, renew)
}

type SSHApprovalPreview struct {
	RequestID        string `json:"request_id"`
	Fingerprint      string `json:"fingerprint"`
	PublicKey        string `json:"public_key"`
	Account          string `json:"account"`
	SetupNeeded      bool   `json:"setup_needed"`  // Approval starts with the setup of the Windows SSH server.
	ExistingOnly     bool   `json:"existing_only"` // Windows protects the key list of administrators.
	AuthorizeCommand string `json:"authorize_command,omitempty"`
	AutoMatch        bool   `json:"auto_match"`
	ExistingSelected bool   `json:"existing_selected"`
}

// authorizeAdministratorKey is a PowerShell command for the protected key list
// of administrators. The app shows it and never runs it. The empty value ends a
// last line that has no line break. Windows ignores a list that others can edit.
func (p sshPair) authorizeAdministratorKey(public string) string {
	return `$keys = "$env:ProgramData\ssh\administrators_authorized_keys"; Add-Content -LiteralPath $keys -Encoding ascii -Value '', '` +
		p.keyLine(public) + `'; icacls $keys /inheritance:r /grant '*S-1-5-32-544:F' '*S-1-5-18:F'`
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
	account, err := d.sshAccount()
	if err != nil {
		return nil, err
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(r.PublicKey))
	if err != nil {
		return nil, err
	}
	preview := &SSHApprovalPreview{RequestID: r.id(), Fingerprint: ssh.FingerprintSHA256(key), PublicKey: r.PublicKey, Account: account.login,
		SetupNeeded: host.localPort == 0, ExistingOnly: account.administrator, AutoMatch: !r.Existing && len(r.Hints) > 0, ExistingSelected: r.Existing}
	if account.administrator {
		preview.AuthorizeCommand = host.authorizeAdministratorKey(r.PublicKey)
	}
	return preview, nil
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
	host, _, err := d.reviewedSSHRequest(projectID, deviceID, requestID)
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
	host, r, err := d.reviewedSSHRequest(projectID, deviceID, requestID)
	if err != nil {
		return err
	}
	return d.approveSSHRequest(host, *r, alreadyAuthorized)
}

// DeclinePeerSSH refuses a request. An earlier approval ends as well, because
// the other PC replaced it with this request.
func (d *WindowService) DeclinePeerSSH(projectID, deviceID, requestID string) error {
	d.remoteSetupMu.Lock()
	defer d.remoteSetupMu.Unlock()
	host, r, err := d.reviewedSSHRequest(projectID, deviceID, requestID)
	if err != nil {
		return err
	}
	entry, err := d.registry().Read(projectID)
	if err != nil {
		return err
	}
	if err := d.withdrawSSH(entry, deviceID); err != nil {
		return err
	}
	return host.refuse(*r)
}

func (d *WindowService) reviewedSSHRequest(projectID, deviceID, requestID string) (sshPeerHost, *sshPairRequest, error) {
	host, err := d.sshPeer(projectID, "", deviceID)
	if err != nil {
		return host, nil, err
	}
	r, err := host.reviewRequest(requestID)
	return host, r, err
}

// PeerSSHCheck also tells the window that a connection starts with the setup of
// the Windows SSH client.
type PeerSSHCheck struct {
	PeerSSHStatus
	ClientMissing bool `json:"client_missing"`
}

func (d *WindowService) CheckPeerSSH(projectID, deviceID string) (PeerSSHCheck, error) {
	status, err := d.checkPeerSSH(context.Background(), projectID, "", deviceID)
	_, missing := nativeSSHClient()
	return PeerSSHCheck{status, missing != nil}, err
}

func (d *WindowService) SetupSSHClient() error {
	_, err := d.installSSHClient()
	return err
}

func (d *WindowService) SetupSSHServer() (uint16, error) {
	d.installMu.Lock()
	defer d.installMu.Unlock()
	port, err := configureOpenSSH(false)
	if err != nil {
		return 0, err
	}
	return port, atomicfile.WriteJSON(filepath.Join(d.root, sshHostPortFile), port)
}
