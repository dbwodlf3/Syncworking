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
	if !deviceIDPattern.MatchString(deviceID) {
		return PeerSSHStatus{}, errPeerDesktopOffline
	}
	app, peers, err := d.lockDirectProject(projectID, folderID)
	if err != nil {
		return PeerSSHStatus{}, err
	}
	app.mu.Unlock()
	for _, peer := range peers {
		if peer.ID != deviceID || !peer.DirectLAN || peer.connectedIP == "" {
			continue
		}
		result := PeerSSHStatus{Address: peer.connectedIP, Port: peer.SSHPort, PortSource: "host_setup"}
		if result.Port == 0 {
			result.Port, result.PortSource = 22, "default"
		}
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		result.Status = probeSSH(probeCtx, net.JoinHostPort(result.Address, strconv.Itoa(int(result.Port))))
		return result, ctx.Err()
	}
	return PeerSSHStatus{}, errPeerDesktopOffline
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
