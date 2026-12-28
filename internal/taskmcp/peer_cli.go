package taskmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// RunPeerSSH uses the running desktop's TLS-protected local API. The CLI and
// MCP therefore resolve the same workspace, live device and SSH approval.
func RunPeerSSH(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error) {
	const usage = "usage: ssh list | check <device> | request <device> | git-status <device> (run it inside a shared folder)"
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(stdout, usage)
		return 0, nil
	}
	if len(args) != 1 && len(args) != 2 {
		return 2, errors.New(usage)
	}
	action := args[0]
	if (action == "list") != (len(args) == 1) || (action != "list" && action != "check" && action != "request" && action != "git-status") {
		return 2, errors.New(usage)
	}
	api, err := newLocalAPI("", "", agentapi.ManagementTokenFile)
	if err != nil {
		return 1, err
	}
	defer api.close()
	c := &connection{api: api}
	if c.workspace, err = os.Getwd(); err != nil {
		return 1, err
	}
	var peers agentapi.DesktopPeers
	if err := c.request(ctx, "POST", "/desktop/list_peer_desktops", "", "", struct{}{}, &peers); err != nil {
		return 1, err
	}
	if action == "list" {
		return 0, json.NewEncoder(stdout).Encode(peers)
	}
	id, err := namedSSHDevice(peers, args[1])
	if err != nil {
		return 1, err
	}
	return c.peerCLIAction(ctx, action, id, stdout, stderr)
}

var cliDeviceID = regexp.MustCompile("^(?i:" + projects.DeviceIDFormat + ")$")

func namedSSHDevice(peers agentapi.DesktopPeers, name string) (string, error) {
	for _, p := range peers.Peers {
		if strings.EqualFold(p.DeviceID, name) {
			return p.DeviceID, nil
		}
	}
	missing := errors.New("device is not directly connected in this project; check ssh list")
	if cliDeviceID.MatchString(name) {
		return "", missing
	}
	var found string
	for _, p := range peers.Peers {
		if strings.EqualFold(p.Name, name) {
			if found != "" {
				return "", errors.New("several connected devices use that name; use the device ID from ssh list")
			}
			found = p.DeviceID
		}
	}
	if found == "" {
		return "", missing
	}
	return found, nil
}

func (c *connection) peerCLIAction(ctx context.Context, action, id string, stdout, stderr io.Writer) (int, error) {
	target := agentapi.PeerSSH{DeviceID: id}
	call := func(method string, result any) error {
		return c.request(ctx, "POST", "/ssh/"+method, "", "", target, result)
	}
	if action == "request" {
		var response map[string]string
		if err := call("request_peer_ssh", &response); err != nil {
			return 1, err
		}
		return 0, json.NewEncoder(stdout).Encode(response)
	}
	var status agentapi.PeerSSHStatus
	if err := call("check_peer_ssh", &status); err != nil {
		return 1, err
	}
	if action == "check" {
		return 0, json.NewEncoder(stdout).Encode(status)
	}
	if status.Login == "" {
		return 1, errors.New("update the running Syncworking app on both PCs to a version with SSH pairing")
	}
	if status.Login == "pairing_required" {
		var response map[string]string
		if err := call("request_peer_ssh", &response); err != nil {
			return 1, err
		}
		status.Login = "awaiting_approval"
	}
	if status.Login == "client_missing" {
		var response map[string]string
		if err := call("request_peer_ssh", &response); err != nil {
			return 1, err
		}
		if err := call("check_peer_ssh", &status); err != nil {
			return 1, err
		}
	}
	if status.Login == "awaiting_approval" {
		fmt.Fprintln(stderr, "Select Review SSH request at the top of the Syncworking window on the receiving PC.")
		if !status.PairingAdvertised {
			fmt.Fprintln(stderr, "The peer has not advertised SSH pairing yet. Check its Syncworking version and sync status.")
		}
		pending := errors.New("SSH approval is still pending. Retry git-status after approval.")
		wait, cancel := context.WithTimeoutCause(ctx, 2*time.Minute, pending)
		defer cancel()
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for status.Login == "awaiting_approval" {
			select {
			case <-wait.Done():
				return 1, context.Cause(wait)
			case <-ticker.C:
				// Bind the request itself to the approval deadline too.
				if err := c.request(wait, "POST", "/ssh/check_peer_ssh", "", "", target, &status); err != nil {
					if cause := context.Cause(wait); cause != nil {
						return 1, cause
					}
					return 1, err
				}
			}
		}
	}
	if status.Login != "authenticated" {
		return 1, fmt.Errorf("SSH service %s, login %s", status.Status, status.Login)
	}
	var result agentapi.GitStatusResult
	if err := call("get_peer_git_status", &result); err != nil {
		return 1, err
	}
	fmt.Fprintln(stdout, result.Output)
	if result.Truncated {
		fmt.Fprintln(stderr, "Git output was truncated.")
	}
	return result.ExitCode, nil
}
