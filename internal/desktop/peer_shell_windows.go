//go:build !headless

package desktop

import (
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"golang.org/x/sys/windows"
)

// terminalCommand returns the arguments for a Windows PowerShell console. The
// console closes with the session, but keeps the message of a failed connection
// on screen. SSH uses exit code 255 for its own errors. A shell that fails on the
// server ends with any code, so whoever expects that keeps the console open.
func terminalCommand(args []string, keepOpen bool) string {
	pause := "; if ($LASTEXITCODE -eq 255) { pause }"
	if keepOpen {
		pause = "; pause"
	}
	return "-NoLogo -NoProfile -Command " + windows.EscapeArg(powerShellSSHCommand(args)+pause)
}

func openSSHTerminal(args []string, keepOpen bool) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	if info, err := os.Stat(filepath.Join(system, "OpenSSH", "ssh.exe")); err != nil || !info.Mode().IsRegular() {
		return errors.New("Windows 선택적 기능에서 이 PC에 OpenSSH 클라이언트를 설치하세요")
	}
	// ShellExecute supplies a new interactive console when called from the GUI.
	shell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	return shellExecute(shell, terminalCommand(args, keepOpen), system)
}

//go:embed openssh_setup.ps1
var sshSetupScript string

func ensureSSHClient() (bool, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return false, err
	}
	_, err = os.Stat(filepath.Join(system, "OpenSSH", "ssh.exe"))
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	_, err = configureOpenSSH(true)
	return true, err
}

func configureOpenSSH(clientOnly bool) (uint16, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return 0, err
	}
	shell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	mode := "$clientOnly = $false\n"
	if clientOnly {
		mode = "$clientOnly = $true\n"
	}
	cmd := exec.Command(shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", mode+sshSetupScript)
	cmd.Dir = system
	process.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			switch failure.ExitCode() {
			case 3010:
				if clientOnly {
					return 0, errors.New("Windows를 다시 시작한 뒤 원격 셸을 다시 여세요")
				}
				return 0, errors.New("Windows를 다시 시작한 뒤 SSH 서버 설정을 다시 실행하세요")
			case 1223:
				return 0, errors.New("OpenSSH 설정의 관리자 승인이 취소됐습니다")
			case 1001:
				return 0, errors.New("Windows OpenSSH 서비스의 LAN 수신 포트를 확인할 수 없습니다")
			case 1002:
				return 0, errors.New("기존 방화벽 정책을 확인한 뒤 SSH 서버 설정을 다시 실행하세요")
			}
		}
		if clientOnly {
			return 0, errors.New("Windows 선택적 기능에서 이 PC에 OpenSSH 클라이언트를 설치하세요")
		}
		return 0, errors.New("OpenSSH 서버를 시작하지 못했습니다. Windows 선택적 기능과 sshd 서비스를 확인하세요")
	}
	port, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 16)
	if err != nil || (port == 0) != clientOnly {
		return 0, errors.New("Windows OpenSSH 서비스의 LAN 수신 포트를 확인할 수 없습니다")
	}
	return uint16(port), nil
}
