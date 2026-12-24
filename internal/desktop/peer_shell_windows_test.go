//go:build !headless

package desktop

import (
	"bufio"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFailedSSHTerminalStaysOpen(t *testing.T) {
	if _, err := nativeSSHClient(); err != nil {
		t.Skip("Windows OpenSSH Client unavailable")
	}
	for _, tc := range []struct {
		args     []string
		keepOpen bool
		output   string
		stays    bool
	}{
		{[]string{"-V"}, false, "OpenSSH", false},
		{[]string{"-V"}, true, "OpenSSH", true},
		{[]string{"-o", "Unknown Option=1", "192.0.2.10"}, false, "option", true},
	} {
		cmd := exec.Command("powershell.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CmdLine: "powershell.exe " + terminalCommand(tc.args, tc.keepOpen)}
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(stderr).ReadString('\n')
		if err != nil || !strings.Contains(line, tc.output) {
			t.Fatalf("SSH reported %q, %v", line, err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		if tc.stays {
			select {
			case <-ended:
				t.Fatal("the message disappeared with the window")
			case <-time.After(300 * time.Millisecond):
			}
			if _, err := io.WriteString(stdin, "\r\n"); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("the terminal did not close")
		}
	}
}
