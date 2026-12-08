//go:build !headless

package desktop

import (
	"slices"
	"strings"
	"testing"
)

func TestPeerShellConnection(t *testing.T) {
	device := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	const addr = "192.0.2.10"
	base := []string{"-t", "-o", "HostName=" + addr, "-o", "HostKeyAlias=syncworking-" + strings.ToLower(device),
		"-o", "ProxyCommand=none", "-o", "ControlPath=none", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-p"}
	args, err := peerSSHArgs(addr, device, PeerShellOptions{Port: 22})
	if err != nil || !slices.Equal(args, append(slices.Clone(base), "22", addr)) {
		t.Fatalf("default shell arguments %v, %v", args, err)
	}
	options := PeerShellOptions{Port: 2222, User: `EXAMPLE\Project User`, PowerShell: true}
	args, err = peerSSHArgs(addr, device, options)
	want := append(slices.Clone(base), "2222", "-l", options.User, addr, "powershell.exe", "-NoLogo")
	if err != nil || !slices.Equal(args, want) {
		t.Fatalf("PowerShell arguments %v, %v", args, err)
	}
	copied := powerShellSSHCommand(args)
	if !strings.HasPrefix(copied, "& ([IO.Path]::Combine([Environment]::SystemDirectory, 'OpenSSH', 'ssh.exe')) ") ||
		!strings.Contains(copied, `-l 'EXAMPLE\Project User' `+addr) {
		t.Fatalf("copied SSH invocation %q", copied)
	}
	for _, tc := range []struct {
		address, device, user string
		port                  int
	}{
		{"", device, "", 22},
		{"peer.example", device, "", 22},
		{addr, "unknown", "", 22},
		{addr, device, "", 0},
		{addr, device, "", 65536},
		{addr, device, "-option", 22},
		{addr, device, "a\nb", 22},
		{addr, device, "account;extra", 22},
	} {
		if _, err := peerSSHArgs(tc.address, tc.device, PeerShellOptions{User: tc.user, Port: tc.port}); err == nil {
			t.Errorf("accepted invalid selection %+v", tc)
		}
	}
}
