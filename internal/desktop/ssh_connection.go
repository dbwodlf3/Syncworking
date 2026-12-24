package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/crypto/ssh"
)

type PeerShellOptions struct {
	User       string `json:"user"`
	Port       int    `json:"port"`
	PowerShell bool   `json:"powershell"`
	Paired     bool   `json:"paired"`
	KeepOpen   bool   `json:"keep_open"` // The terminal stays after the session, so that its message can be read.
}

var shellLoginPattern = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{M}\p{N}_.@\\ $-]*$`)

func validSSHLogin(user string) bool {
	return len(user) <= 256 && (user == "" || shellLoginPattern.MatchString(user))
}

func peerSSHArgs(address, deviceID string, options PeerShellOptions) ([]string, error) {
	ip, err := netip.ParseAddr(address)
	if err != nil || !ip.Is4() || !deviceIDPattern.MatchString(deviceID) {
		return nil, errPeerDesktopOffline
	}
	user := strings.TrimSpace(options.User)
	if options.Port < 1 || options.Port > 65535 || !validSSHLogin(user) {
		return nil, errors.New("SSH 계정 이름과 포트(1–65535)를 확인하세요")
	}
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

type sshPeerHost struct {
	sshPair
	entryID           string
	address           string
	port              uint16
	localPort         uint16
	folders           []projects.Folder
	shared            []string
	pairingAdvertised bool
}

func (d *Desktop) sshPeer(projectID, folderID, deviceID string) (sshPeerHost, error) {
	if !deviceIDPattern.MatchString(deviceID) {
		return sshPeerHost{}, errPeerDesktopOffline
	}
	app, peers, err := d.lockDirectProject(projectID, folderID)
	if err != nil {
		return sshPeerHost{}, err
	}
	defer app.mu.Unlock()
	app.engine.mu.Lock()
	defer app.engine.mu.Unlock()
	s := app.engine.active
	if s == nil || !deviceIDPattern.MatchString(s.deviceID) {
		return sshPeerHost{}, errPeerDesktopOffline
	}
	for _, peer := range peers {
		if peer.ID == deviceID && peer.DirectLAN && peer.connectedIP != "" {
			host := sshPeerHost{entryID: projectID, sshPair: sshPair{s.projectID, s.deviceID, deviceID, s.manifestDir},
				address: peer.connectedIP, port: peer.SSHPort, folders: append([]projects.Folder(nil), app.active.Project.Folders...)}
			_, err := manifest.Read(filepath.Join(d.root, sshHostPortFile), &host.localPort)
			if err != nil {
				return sshPeerHost{}, err
			}
			roots, err := d.registeredProgramRoots()
			if err != nil {
				return sshPeerHost{}, err
			}
			if err := privateSSHPath(host.localDir(), roots); err != nil {
				return sshPeerHost{}, err
			}
			host.shared = roots
			host.pairingAdvertised = s.hasSSHPairing(deviceID)
			return host, nil
		}
	}
	return sshPeerHost{}, errPeerDesktopOffline
}

func privateSSHPath(path string, shared []string) error {
	resolved, err := projects.ResolveFolderPath(path)
	if err != nil {
		return err
	}
	for _, share := range shared {
		physical, err := projects.ResolveFolderPath(share)
		if err != nil {
			return err
		}
		if projects.FoldersOverlap(share, path) || projects.FoldersOverlap(physical, resolved) {
			return errors.New("SSH 키는 동기화 폴더 밖에 보관해야 합니다")
		}
	}
	return nil
}

func (d *Desktop) selectedSSHIdentity(path string) (string, error) {
	roots, err := d.registeredProgramRoots()
	if err != nil {
		return "", err
	}
	return sshIdentityFile(path, roots)
}

func sshIdentityFile(path string, roots []string) (string, error) {
	pub, ok := process.LocalFile(path, roots)
	identity, hasSuffix := strings.CutSuffix(pub, ".pub")
	if ok && hasSuffix {
		if _, ok := process.LocalFile(identity, roots); ok {
			return identity, nil
		}
	}
	return "", errors.New("공유 폴더 밖에서 기존 SSH 키의 .pub 파일을 선택하세요")
}

func availableSSHIdentities(shared []string) map[string]string {
	result := map[string]string{}
	home, err := os.UserHomeDir()
	if err != nil {
		return result
	}
	dir := filepath.Join(home, ".ssh")
	if err := privateSSHPath(dir, shared); err != nil {
		return result
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return result
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".pub") || len(result) >= 32 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		identity, err := sshIdentityFile(path, shared)
		if err != nil {
			continue
		}
		b, err := atomicfile.ReadRegular(path, 8192)
		if err != nil {
			continue
		}
		key, _, options, rest, err := ssh.ParseAuthorizedKey(b)
		if err == nil && len(options) == 0 && len(bytes.TrimSpace(rest)) == 0 {
			result[ssh.FingerprintSHA256(key)] = identity
		}
	}
	return result
}

// installSSHClient reports whether this PC had no Windows SSH client before.
func (d *Desktop) installSSHClient() (bool, error) {
	if d.prepareSSHClient == nil {
		return false, nil
	}
	d.installMu.Lock()
	defer d.installMu.Unlock()
	return d.prepareSSHClient()
}

func (d *Desktop) requestPeerSSH(ctx context.Context, projectID, folderID, deviceID, identity string, renew bool) (string, error) {
	d.sshPairMu.Lock()
	defer d.sshPairMu.Unlock()
	host, err := d.sshPeer(projectID, folderID, deviceID)
	if err != nil {
		return "", err
	}
	installed, err := d.installSSHClient()
	if err != nil {
		return "", err
	}
	if installed {
		if host, err = d.sshPeer(projectID, folderID, deviceID); err != nil {
			return "", err
		}
	}
	return host.askApproval(ctx, folderID, identity, renew)
}

// askApproval returns "requested" once a person on the other PC has to decide.
// It returns the login state instead if an approval exists that a new request
// would not improve. To replace that approval, renew or name an identity.
func (h sshPeerHost) askApproval(ctx context.Context, folderID, identity string, renew bool) (string, error) {
	if identity != "" {
		return "requested", h.request(identity, true, nil)
	}
	_, _, err := h.pairedArgs(false, false)
	answered := !errors.Is(err, errSSHNeedsPairing) && !errors.Is(err, errSSHAwaiting)
	if answered && !renew {
		status, err := h.check(ctx, folderID)
		if err != nil {
			return "", err
		}
		switch status.Login {
		case "revoked", "invalid_pairing", "host_key_mismatch", "permission_denied":
			renew = true // The other PC does not show an answered request again.
		default:
			return status.Login, nil
		}
	}
	return "requested", h.request("", renew, availableSSHIdentities(h.shared))
}

func (h sshPeerHost) reviewRequest(id string) (*sshPairRequest, error) {
	r, err := h.incomingRequest()
	if err != nil {
		return nil, err
	}
	if r == nil || r.id() != id {
		return nil, errors.New("SSH 요청이 변경됐습니다. 기기와 공개키를 다시 확인하세요")
	}
	return r, nil
}

var errSSHNeedsPairing = errors.New("이 PC에서 SSH 연결을 요청하고 상대 PC의 Syncworking에서 승인하세요")
var errSSHAwaiting = errors.New("상대 PC에서 SSH 요청 승인을 기다리고 있습니다")
var errSSHPairRevoked = errors.New("상대 PC에서 SSH 요청을 거절했거나 승인을 취소했습니다. 필요하면 다시 요청하세요")

func sshConfigPath(name string) (string, error) {
	if !filepath.IsAbs(name) || strings.ContainsAny(name, "\"\r\n\x00") || strings.Contains(name, "${") {
		return "", errors.New("SSH 설정에서 사용할 수 없는 파일 경로입니다")
	}
	return `"` + strings.ReplaceAll(filepath.ToSlash(name), "%", "%%") + `"`, nil
}

func (h sshPeerHost) pairedArgs(terminal, powershell bool) ([]string, *sshPairGrant, error) {
	profile, err := h.profile()
	if err != nil {
		return nil, nil, err
	}
	if profile == nil {
		return nil, nil, errSSHNeedsPairing
	}
	g, err := h.approved(profile)
	if err != nil {
		return nil, nil, err
	}
	if g == nil {
		return nil, nil, errSSHAwaiting
	}
	port := h.port
	if port == 0 {
		port = g.Port
	}
	args, err := peerSSHArgs(h.address, h.peer, PeerShellOptions{User: g.User, Port: int(port), PowerShell: powershell})
	if err != nil {
		return nil, nil, err
	}
	if !terminal {
		args[0] = "-T"
	}
	dir := h.localDir()
	known := filepath.Join(dir, "hosts-"+g.Request)
	line := []byte("syncworking-" + strings.ToLower(h.peer) + " " + g.HostKey + "\n")
	existing, err := atomicfile.ReadRegular(known, 8192)
	if errors.Is(err, os.ErrNotExist) {
		err = atomicfile.Create(known, line)
		if errors.Is(err, os.ErrExist) {
			existing, err = atomicfile.ReadRegular(known, 8192)
		} else if err == nil {
			existing = line
		}
	}
	if err == nil && !bytes.Equal(existing, line) {
		return nil, nil, errors.New("승인한 SSH 호스트 키가 바뀌었습니다. 새 페어링을 요청하세요")
	}
	if err != nil {
		return nil, nil, err
	}
	knownName, err := sshConfigPath(known)
	if err != nil {
		return nil, nil, err
	}
	selected := profile.Identity
	if g.IdentityHint != "" {
		selected = profile.Identities[g.IdentityHint]
	}
	if _, ok := process.LocalFile(selected, h.shared); !ok {
		return nil, nil, errors.New("승인된 SSH 키 파일을 확인하세요")
	}
	identity, err := sshConfigPath(selected)
	if err != nil {
		return nil, nil, err
	}
	config := filepath.Join(dir, "config-"+g.Request)
	settings := "Host *\n  StrictHostKeyChecking yes\n  GlobalKnownHostsFile none\n  UpdateHostKeys no\n  CheckHostIP no\n  IdentitiesOnly yes\n  PreferredAuthentications publickey\n  ConnectTimeout 5\n  UserKnownHostsFile " + knownName + "\n  IdentityFile " + identity + "\n"
	if err := manifest.WriteBytes(config, []byte(settings)); err != nil {
		return nil, nil, err
	}
	args = append([]string{"-F", config}, args...)
	if !terminal {
		args = append([]string{"-o", "BatchMode=yes"}, args...)
	}
	return args, g, nil
}

// Login is proven by output from the server's shell. A banner, an echoed
// command or a clean client exit alone cannot produce a successful check.
func checkSSHLogin(ctx context.Context, client string, args []string) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	marker := "syncworking-" + rand.Text()
	cmd := exec.CommandContext(ctx, client, args...)
	cmd.Dir = filepath.Dir(client)
	cmd.Stdin = strings.NewReader("echo " + marker + "\nexit\n")
	var out, diagnostic sshOutput
	cmd.Stdout, cmd.Stderr = &out, &diagnostic
	cmd.WaitDelay = time.Second
	process.HideWindow(cmd)
	if cmd.Run() != nil {
		message := diagnostic.data.String()
		switch {
		case strings.Contains(message, "Host key verification failed"), strings.Contains(message, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
			return "host_key_mismatch"
		case strings.Contains(message, "Permission denied"):
			return "permission_denied"
		default:
			return "login_failed"
		}
	}
	for line := range strings.SplitSeq(out.data.String(), "\n") {
		if strings.TrimSpace(line) == marker {
			return "authenticated"
		}
	}
	return "login_failed"
}

type sshOutput struct{ data bytes.Buffer }

func (b *sshOutput) Write(data []byte) (int, error) {
	n := len(data)
	if remaining := (64 << 10) - b.data.Len(); remaining > 0 {
		_, _ = b.data.Write(data[:min(remaining, n)])
	}
	return n, nil
}
