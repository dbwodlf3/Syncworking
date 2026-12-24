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
	"slices"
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

// matchAuthorizedSSHKey looks for a requested key in the account's key list. It
// returns nothing for the key in the request, and otherwise the hint that names
// one of the other keys on the requesting PC.
func matchAuthorizedSSHKey(account sshHostAccount, request sshPairRequest) (string, error) {
	requested, _, _, _, err := ssh.ParseAuthorizedKey([]byte(request.PublicKey))
	if err != nil {
		return "", err
	}
	hints := []string{request.keyHint(ssh.FingerprintSHA256(requested))}
	if !request.Existing {
		hints = append(hints, request.Hints...)
	}
	match := func(i int) (string, error) {
		if i < 0 || i >= len(hints) {
			return "", errors.New("이 계정에 등록된 SSH 키 중에서 요청한 키를 찾지 못했습니다. 키를 등록한 뒤 다시 시도하세요")
		}
		if i == 0 {
			return "", nil
		}
		return hints[i], nil
	}
	b, err := atomicfile.ReadRegular(account.authorizedFile, 1<<20)
	if err == nil {
		for line := range bytes.SplitSeq(b, []byte{'\n'}) {
			if key, _, _, _, err := ssh.ParseAuthorizedKey(line); err == nil {
				if i := slices.Index(hints, request.keyHint(ssh.FingerprintSHA256(key))); i >= 0 {
					return match(i)
				}
			}
		}
	}
	if !account.administrator || !errors.Is(err, os.ErrPermission) {
		return match(-1)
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
	}{request.ReplyTo[:], hints})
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
		if exit.ExitCode() == 1223 {
			return "", errors.New("Windows의 기존 SSH 키 확인 승인이 취소됐습니다")
		}
		return match(exit.ExitCode() - 2000)
	}
	return match(-1)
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
