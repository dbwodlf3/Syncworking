package desktop

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

type PeerSSHStatus = agentapi.PeerSSHStatus

func (d *Desktop) checkPeerSSH(ctx context.Context, projectID, folderID, deviceID string) (PeerSSHStatus, error) {
	host, err := d.sshPeer(projectID, folderID, deviceID)
	if err != nil {
		return PeerSSHStatus{}, err
	}
	return host.check(ctx, folderID)
}

func (host sshPeerHost) check(ctx context.Context, folderID string) (PeerSSHStatus, error) {
	result := PeerSSHStatus{Address: host.address, Port: host.port, PortSource: "host_setup", Login: "not_checked", PairingAdvertised: host.pairingAdvertised}
	args, grant, pairErr := host.pairedArgs(false, false)
	if result.Port == 0 && grant != nil {
		result.Port, result.PortSource = grant.Port, "pairing"
	}
	if result.Port == 0 {
		result.Port, result.PortSource = 22, "default"
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	result.Status = probeSSH(probeCtx, net.JoinHostPort(result.Address, strconv.Itoa(int(result.Port))))
	cancel()
	switch {
	case errors.Is(pairErr, errSSHNeedsPairing):
		result.Login = "pairing_required"
	case errors.Is(pairErr, errSSHAwaiting):
		result.Login = "awaiting_approval"
	case errors.Is(pairErr, errSSHPairRevoked):
		result.Login = "revoked"
	case pairErr != nil:
		result.Login = "invalid_pairing"
	case result.Status == "ready":
		client, err := nativeSSHClient()
		if err != nil {
			result.Login = "client_missing"
		} else if result.Login = checkSSHLogin(ctx, client, args); result.Login == "authenticated" {
			result.SSHArgv = append([]string{client}, args...)
			result.Folders = make(map[string]string)
			for _, f := range host.folders {
				if path := grant.Folders[f.ID]; path != "" && (folderID == "" || f.ID == folderID) {
					result.Folders[f.ID] = path
				}
			}
		}
	}
	return result, ctx.Err()
}

// The client reads a bounded SSH identification string and sends no data.
func probeSSH(ctx context.Context, endpoint string) string {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", endpoint)
	if err != nil {
		var netErr net.Error
		switch {
		case errors.As(err, &netErr) && netErr.Timeout():
			return "timeout"
		case errors.Is(err, syscall.ECONNREFUSED) || (runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061))): // WSAECONNREFUSED
			return "refused"
		default:
			return "unreachable"
		}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	}
	reader := bufio.NewReader(io.LimitReader(conn, 4096))
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "no_ssh_banner"
		}
		if !strings.HasPrefix(line, "SSH-") {
			continue // RFC 4253 allows text lines before the identification.
		}
		if len(line) <= 255 {
			for _, prefix := range []string{"SSH-2.0-", "SSH-1.99-"} {
				version, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), prefix)
				if ok && version != "" && version[0] != ' ' && strings.IndexFunc(version, func(r rune) bool { return r < ' ' || r > '~' }) < 0 {
					return "ready"
				}
			}
		}
		return "no_ssh_banner"
	}
}
