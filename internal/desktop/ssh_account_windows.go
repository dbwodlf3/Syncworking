package desktop

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/windows"
)

func localSSHAccount() (sshHostAccount, error) {
	u, err := user.Current()
	if err != nil {
		return sshHostAccount{}, err
	}
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return sshHostAccount{}, err
	}
	account := sshHostAccount{login: u.Username, home: u.HomeDir, publicHostFile: filepath.Join(data, "ssh", "ssh_host_ed25519_key.pub")}
	if host, err := os.Hostname(); err == nil {
		if domain, name, ok := strings.Cut(u.Username, `\`); ok && strings.EqualFold(domain, host) {
			account.login = name
		}
	}
	groups, err := windows.GetCurrentProcessToken().GetTokenGroups()
	if err != nil {
		return sshHostAccount{}, err
	}
	for _, group := range groups.AllGroups() {
		// A filtered token retains Administrators as a deny-only SID.
		if group.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			account.administrator = true
			break
		}
	}
	account.authorizedFile = filepath.Join(account.home, ".ssh", "authorized_keys")
	if account.administrator {
		account.authorizedFile = filepath.Join(data, "ssh", "administrators_authorized_keys")
	}
	return account, nil
}

//go:embed ssh_authorized_match.ps1
var matchAdminKeysScript string

func matchAuthorizedSSHKey(account sshHostAccount, request sshPairRequest) (string, error) {
	noMatch := errors.New("이미 등록한 SSH 키를 찾지 못했습니다. 요청하는 PC에서 기존 공개키를 선택하거나, 새 키는 받는 PC의 표준 계정에서 승인하세요")
	if request.Existing {
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(request.PublicKey))
		if err != nil {
			return "", noMatch
		}
		request.Hints = []string{request.keyHint(ssh.FingerprintSHA256(key))}
	}
	if len(request.Hints) == 0 {
		return "", noMatch
	}
	b, err := atomicfile.ReadRegular(account.authorizedFile, 1<<20)
	if err == nil {
		for line := range bytes.SplitSeq(b, []byte{'\n'}) {
			key, _, _, _, err := ssh.ParseAuthorizedKey(line)
			if err != nil {
				continue
			}
			hint := request.keyHint(ssh.FingerprintSHA256(key))
			for _, offer := range request.Hints {
				if offer == hint {
					return hint, nil
				}
			}
		}
		return "", noMatch
	}
	if !account.administrator || !errors.Is(err, os.ErrPermission) {
		return "", noMatch
	}
	// The elevated reader accepts salted public fingerprints and returns only
	// the matching index. It has no parameter for a path or a shell command.
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(struct {
		Salt  []byte
		Hints []string
	}{request.ReplyTo[:], request.Hints})
	if err != nil {
		return "", err
	}
	script := strings.Replace(matchAdminKeysScript, "__PUBLIC_HINTS__", base64.StdEncoding.EncodeToString(data), 1)
	cmd := exec.Command(filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Dir = system
	process.HideWindow(cmd)
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		i := exit.ExitCode() - 2000
		if i >= 0 && i < len(request.Hints) {
			return request.Hints[i], nil
		}
		if exit.ExitCode() == 1223 {
			return "", errors.New("Windows의 기존 SSH 키 확인 승인이 취소됐습니다")
		}
	}
	return "", noMatch
}

func nativeSSHClient() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	name := filepath.Join(dir, "OpenSSH", "ssh.exe")
	_, err = os.Stat(name)
	return name, err
}
