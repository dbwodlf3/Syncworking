//go:build !headless

package desktop

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

type PeerShellOptions struct {
	User       string `json:"user"`
	Port       int    `json:"port"`
	PowerShell bool   `json:"powershell"`
}

var shellLoginPattern = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{M}\p{N}_.@\\ $-]*$`)

func peerSSHArgs(address, deviceID string, options PeerShellOptions) ([]string, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil || !ip.Is4() || !deviceIDPattern.MatchString(deviceID) {
		return nil, errPeerDesktopOffline
	}
	user := strings.TrimSpace(options.User)
	if options.Port < 1 || options.Port > 65535 || len(user) > 256 || (user != "" && !shellLoginPattern.MatchString(user)) {
		return nil, errors.New("SSH 계정 이름과 포트(1–65535)를 확인하세요")
	}
	// Keep the host key tied to this project device when its LAN address changes.
	args := []string{"-t", "-o", "HostName=" + ip.String(), "-o", "HostKeyAlias=syncworking-" + strings.ToLower(deviceID),
		"-o", "ProxyCommand=none", "-o", "ControlPath=none", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-p", strconv.Itoa(options.Port)}
	if user != "" {
		args = append(args, "-l", user)
	}
	args = append(args, ip.String())
	if options.PowerShell {
		args = append(args, "powershell.exe", "-NoLogo")
	}
	return args, nil
}

func (d *WindowService) shellArgsForPeer(projectID, deviceID string, options PeerShellOptions) ([]string, error) {
	app, peers, err := d.lockDirectProject(projectID, "")
	if err != nil {
		return nil, err
	}
	defer app.mu.Unlock()
	return peerSSHArgs(directPeerAddress(peers, deviceID), deviceID, options)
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
		if strings.ContainsAny(arg, " $'") {
			arg = "'" + strings.ReplaceAll(arg, "'", "''") + "'"
		}
		parts = append(parts, arg)
	}
	return strings.Join(parts, " ")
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
