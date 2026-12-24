package desktop

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/crypto/ssh"
)

type sshHostAccount struct {
	login, home, publicHostFile, authorizedFile string
	administrator                               bool
}

type sshHostApproval struct {
	Self    string
	Request sshPairRequest
	Revoked bool `json:",omitempty"`
	Pending bool `json:",omitempty"`
}

// Every key that this app authorizes carries these limits and the pairing that
// it belongs to.
const (
	managedKeyOptions = "no-agent-forwarding,no-port-forwarding,no-X11-forwarding "
	managedKeyComment = "Syncworking-"
)

func (p sshPair) approvalPath() string { return filepath.Join(p.localDir(), "approved-request.json") }
func (p sshPair) keyComment() string   { return managedKeyComment + p.project + "-" + p.peer }
func (p sshPair) keyLine(public string) string {
	return managedKeyOptions + public + " " + p.keyComment()
}

// withdrawSSH disables the keys that this PC authorized for a device and tells
// its PC. The caller serializes it with approvals. It needs no live connection.
// The approval stays on record after a failure, so that a person can try again.
func (d *Desktop) withdrawSSH(entry projects.Entry, deviceID string) error {
	if !deviceIDPattern.MatchString(deviceID) {
		return errors.New("SSH 기기를 확인하세요")
	}
	p := sshPair{project: entry.Project.ID, peer: deviceID, manifest: d.projectManifestDir(entry)}
	var approval sshHostApproval
	found, err := manifest.Read(p.approvalPath(), &approval)
	if err != nil || !found || approval.Revoked {
		return err
	}
	if !deviceIDPattern.MatchString(approval.Self) {
		return errors.New("SSH 승인 기록을 확인하세요")
	}
	p.self = approval.Self
	account, err := d.sshAccount()
	if err != nil {
		return err
	}
	if err := updateManagedSSHKeys(account.home, p.keyComment(), nil); err != nil {
		log.Printf("withdrawing an SSH key: %v", err)
		return codedError{"ssh-key-remains", fmt.Sprintf("이 PC의 SSH 키 목록을 바꾸지 못했습니다. %s 파일에서 이 표시가 있는 줄을 지우세요: %s", authorizedKeysPath(account.home), p.keyComment())}
	}
	return p.refuse(approval.Request)
}

// refuse records that a request gives no access and tells the other PC.
func (p sshPair) refuse(r sshPairRequest) error {
	if err := p.grant(r, sshPairGrant{Revoked: true}); err != nil {
		return err
	}
	if err := os.MkdirAll(p.localDir(), 0700); err != nil {
		return err
	}
	return atomicfile.WriteJSON(p.approvalPath(), sshHostApproval{Self: p.self, Request: r, Revoked: true})
}

func (d *Desktop) withdrawProjectSSH(entry projects.Entry) error {
	dir := filepath.Join(filepath.Dir(d.projectManifestDir(entry)), "ssh")
	records, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, record := range records {
		if record.IsDir() && deviceIDPattern.MatchString(record.Name()) {
			err = errors.Join(err, d.withdrawSSH(entry, record.Name()))
		}
	}
	return err
}

// grantsSSH reports whether a device of the project was approved to sign in here.
func (d *Desktop) grantsSSH(entry projects.Entry) bool {
	pair := sshPair{manifest: d.projectManifestDir(entry)}
	records, _ := os.ReadDir(pair.localDir())
	return slices.ContainsFunc(records, func(record os.DirEntry) bool {
		pair.peer = record.Name()
		var approval sshHostApproval
		found, err := manifest.Read(pair.approvalPath(), &approval)
		return found && err == nil && !approval.Revoked
	})
}

func (d *Desktop) approveSSHRequest(h sshPeerHost, r sshPairRequest, existing bool) error {
	account, err := d.sshAccount()
	if err != nil {
		return err
	}
	data, err := atomicfile.ReadRegular(account.publicHostFile, 8192)
	if err != nil {
		return errors.New("이 PC의 OpenSSH Ed25519 호스트 공개키를 확인하세요")
	}
	key, err := publicSSHKey(data)
	if err != nil || !strings.HasPrefix(key, "ssh-ed25519 ") || !validSSHLogin(account.login) || account.login == "" || h.localPort == 0 {
		return errors.New("이 PC의 SSH 서버 설정과 로그인 계정을 확인하세요")
	}
	g := sshPairGrant{User: account.login, HostKey: key, Folders: make(map[string]string)}
	if existing {
		if g.IdentityHint, err = matchAuthorizedSSHKey(account, r); err != nil {
			return err
		}
	}
	// Matching an OS-protected list may have displayed a Windows prompt.
	h, err = d.sshPeer(h.entryID, "", h.peer)
	if err != nil {
		return err
	}
	if _, err = h.reviewRequest(r.id()); err != nil {
		return err
	}
	g.Port = h.localPort
	g.Registration = filepath.Join(d.library, h.entryID+".json")
	if g.Port == 0 {
		return errors.New("이 PC의 SSH 서버 설정을 확인하세요")
	}
	for _, f := range h.folders {
		g.Folders[f.ID] = f.Path
	}
	if !existing && account.administrator {
		return errors.New("관리자 계정에는 앱이 SSH 키를 등록하지 않습니다. 요청 검토에 표시된 명령으로 키를 등록하고 다시 시도하세요")
	}
	if err := os.MkdirAll(h.localDir(), 0700); err != nil {
		return err
	}
	// Keep a recoverable local record before touching the account. A failed
	// publish can be retried or withdrawn, even after restarting the app.
	approval := sshHostApproval{Self: h.self, Request: r, Pending: true}
	if err := atomicfile.WriteJSON(h.approvalPath(), approval); err != nil {
		return err
	}
	if !existing {
		if err := h.authorizeUserSSHKey(account.home, r.PublicKey, h.shared); err != nil {
			return err
		}
	}
	keep := func(key ssh.PublicKey) bool {
		if g.IdentityHint != "" {
			return r.keyHint(ssh.FingerprintSHA256(key)) == g.IdentityHint
		}
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) == r.PublicKey
	}
	if err := updateManagedSSHKeys(account.home, h.keyComment(), keep); err != nil {
		return err
	}
	if err := h.grant(r, g); err != nil {
		return err
	}
	approval.Pending = false
	return atomicfile.WriteJSON(h.approvalPath(), approval)
}

func authorizedKeysPath(home string) string { return filepath.Join(home, ".ssh", "authorized_keys") }

// Preserve options on a key that the account owner has already restricted. A
// line of another pairing does not count, because it disappears with that one.
func (p sshPair) authorizeUserSSHKey(home, public string, shared []string) error {
	dir := filepath.Join(home, ".ssh")
	// Resolve the prospective path before creating anything beneath the home.
	for _, name := range []string{home, dir, authorizedKeysPath(home)} {
		for _, root := range shared {
			rel, err := filepath.Rel(root, name)
			if err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return errors.New("SSH 키는 동기화 폴더 밖에 보관해야 합니다")
			}
		}
		if info, err := os.Lstat(name); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return errors.New("SSH 키 경로의 링크를 확인하세요")
			}
			if _, ok := process.UnsharedPath(name, shared); !ok {
				return errors.New("SSH 키 경로를 확인하세요")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile("authorized_keys", os.O_RDWR|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("이 계정의 authorized_keys 파일을 확인하세요")
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return errors.New("이 계정의 authorized_keys 파일을 읽을 수 없습니다")
	}
	want, _, _, _, err := ssh.ParseAuthorizedKey([]byte(public))
	if err != nil {
		return err
	}
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		key, comment, _, _, err := ssh.ParseAuthorizedKey(line)
		if err == nil && bytes.Equal(key.Marshal(), want.Marshal()) &&
			(comment == p.keyComment() || !strings.HasPrefix(comment, managedKeyComment)) {
			return nil
		}
	}
	line := p.keyLine(public) + "\n"
	if len(data) != 0 && data[len(data)-1] != '\n' {
		line = "\n" + line
	}
	_, err = io.WriteString(f, line)
	if err != nil {
		return err
	}
	return f.Sync()
}

// Comment out only this device's managed entries. Changing one byte per line
// preserves the account file's ACL, unrelated keys and existing line endings.
func updateManagedSSHKeys(home, comment string, keep func(ssh.PublicKey) bool) error {
	path := authorizedKeysPath(home)
	data, err := atomicfile.ReadRegular(path, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var offsets []int64
	pos := 0
	for line := range bytes.SplitAfterSeq(data, []byte{'\n'}) {
		key, owner, _, _, err := ssh.ParseAuthorizedKey(line)
		if err == nil && owner == comment && (keep == nil || !keep(key)) {
			offsets = append(offsets, int64(pos))
		}
		pos += len(line)
	}
	if len(offsets) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || !bytes.Equal(data, current) {
		return errors.New("SSH 키 목록이 변경됐습니다. 다시 시도하세요")
	}
	for _, offset := range offsets {
		if _, err := f.WriteAt([]byte{'#'}, offset); err != nil {
			return err
		}
	}
	return f.Sync()
}

func (p sshPair) pendingRequest() (*sshPairRequest, error) {
	r, err := p.incomingRequest()
	if err != nil || r == nil {
		return nil, err
	}
	var approved sshHostApproval
	found, err := manifest.Read(p.approvalPath(), &approved)
	if err != nil || found && !approved.Pending && approved.Request.id() == r.id() {
		return nil, err
	}
	return r, nil
}
