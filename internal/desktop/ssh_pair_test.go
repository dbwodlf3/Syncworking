package desktop

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"golang.org/x/crypto/ssh"
)

func testSSHPair(t *testing.T) sshPair {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "manifest")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identity, _, err := createCertificate(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(identity.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(root, "key.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})))
	putFixture(t, filepath.Join(root, "cert.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: identity.Certificate[0]})))
	return sshPair{project: strings.Repeat("a", 32), self: activityDeviceID(identity.Certificate[0]), manifest: dir}
}

func TestConcurrentDedicatedSSHKey(t *testing.T) {
	name := filepath.Join(t.TempDir(), "identity")
	start := make(chan struct{})
	type result struct {
		public string
		err    error
	}
	const callers = 12
	results := make(chan result, callers)
	for range callers {
		go func() {
			<-start
			key, err := dedicatedSSHKey(name)
			results <- result{key, err}
		}()
	}
	close(start)
	var first string
	for range callers {
		got := <-results
		if got.err != nil || got.public == "" || first != "" && first != got.public {
			t.Fatal("concurrent pairing changed the dedicated key", got.err)
		}
		first = got.public
	}
}

func copySSHMessage(t *testing.T, sender, receiver sshPair, kind string) []byte {
	t.Helper()
	name := filepath.Base(sender.messagePath(kind, sender.self, receiver.self))
	b, err := os.ReadFile(filepath.Join(sender.manifest, name))
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(receiver.manifest, name), string(b))
	return b
}

func TestSSHPairing(t *testing.T) {
	client, host := testSSHPair(t), testSSHPair(t)
	client.peer, host.peer = host.self, client.self
	if err := client.request("", false, nil); err != nil {
		t.Fatal(err)
	}
	profile, err := client.profile()
	if err != nil || profile == nil {
		t.Fatal("missing local profile", err)
	}
	if err := client.request("", false, nil); err != nil {
		t.Fatal(err)
	}
	copySSHMessage(t, client, host, "request")
	r, err := host.pendingRequest()
	if err != nil || r == nil || r.id() != profile.Request.id() {
		t.Fatal("request changed on retry", err)
	}
	wrong := host
	wrong.project = strings.Repeat("b", 32)
	if _, err := wrong.incomingRequest(); err == nil {
		t.Fatal("accepted request from another project")
	}
	if _, err := (sshPeerHost{sshPair: host}).reviewRequest("stale"); err == nil {
		t.Fatal("accepted a stale approval")
	}
	g := sshPairGrant{User: "operator", HostKey: r.PublicKey, Port: 2222, Folders: map[string]string{"folder": "private-workspace"}}
	if err := host.grant(*r, g); err != nil {
		t.Fatal(err)
	}
	msg := copySSHMessage(t, host, client, "approval")
	var wire sshPairMessage
	if err := json.Unmarshal(msg, &wire); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(wire.Data, []byte(g.User)) || bytes.Contains(wire.Data, []byte("private-workspace")) {
		t.Fatal("unencrypted approval")
	}
	approved, err := client.approved(profile)
	if err != nil || approved == nil || approved.User != g.User || approved.Folders["folder"] != "private-workspace" {
		t.Fatal("could not use approved profile", err)
	}
	h := sshPeerHost{sshPair: client, address: "192.0.2.10"}
	args, _, err := h.pairedArgs(false, false)
	if err != nil || !strings.Contains(strings.Join(args, " "), "BatchMode=yes") {
		t.Fatal("invalid batch arguments", err)
	}
	g.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testSSHSigner(t).PublicKey())))
	if err := host.grant(*r, g); err != nil {
		t.Fatal(err)
	}
	copySSHMessage(t, host, client, "approval")
	if _, _, err := h.pairedArgs(false, false); err == nil {
		t.Fatal("silent host-key replacement")
	}
	wire.Data[0] ^= 1
	name := client.messagePath("approval", host.self, client.self)
	if err := manifest.Write(name, wire); err != nil {
		t.Fatal(err)
	}
	if _, err := client.approved(profile); err == nil {
		t.Fatal("accepted tampered ciphertext")
	}
	copySSHMessage(t, host, client, "approval")
	if err := client.request("", true, nil); err != nil {
		t.Fatal(err)
	}
	renewed, err := client.profile()
	if err != nil || renewed.Identity != profile.Identity || renewed.Request.id() == r.id() {
		t.Fatal("renewal did not keep the login key and replace the approval", err)
	}
	if got, err := client.approved(renewed); err != nil || got != nil {
		t.Fatal("old approval worked after renewal")
	}
	entries, err := os.ReadDir(client.manifest)
	if err != nil || len(entries) != 2 {
		t.Fatal("unexpected files synchronized", entries, err)
	}
}

func testSSHSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestSSHAccountKeyPreservesPolicy(t *testing.T) {
	home := t.TempDir()
	key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testSSHSigner(t).PublicKey())))
	dir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "authorized_keys")
	existing := `command="echo limited",no-pty ` + key + " external-comment"
	putFixture(t, path, existing)
	if err := authorizeUserSSHKey(home, key, "pair", nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != existing {
		t.Fatal("existing key restrictions changed")
	}
	other := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testSSHSigner(t).PublicKey())))
	if err := authorizeUserSSHKey(home, other, "pair", []string{dir}); err == nil {
		t.Fatal("wrote to synchronized SSH directory")
	}
	for range 2 {
		if err := authorizeUserSSHKey(home, other, "pair", nil); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(b, []byte(existing+"\n")) || strings.Count(string(b), other) != 1 {
		t.Fatal("did not preserve or deduplicate account keys", err)
	}
	if err := updateManagedSSHKeys(home, "pair", nil, nil); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(path)
	if err != nil || string(updated) != strings.Replace(string(b), "\nno-agent", "\n#o-agent", 1) {
		t.Fatal("revocation changed other account data", err)
	}
}

func TestSSHExistingAccountPair(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows account policy")
	}
	local, remote := testSSHPair(t), testSSHPair(t)
	local.peer, remote.peer = remote.self, local.self
	keypath := filepath.Join(t.TempDir(), "selected")
	public, err := dedicatedSSHKey(keypath)
	if err != nil {
		t.Fatal(err)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(public))
	if err != nil {
		t.Fatal(err)
	}
	if err := local.request("", false, map[string]string{ssh.FingerprintSHA256(key): keypath}); err != nil {
		t.Fatal(err)
	}
	copySSHMessage(t, local, remote, "request")
	r, err := remote.incomingRequest()
	if err != nil || r == nil || len(r.Hints) != 1 {
		t.Fatal("missing key hint", err)
	}
	accountFile := filepath.Join(t.TempDir(), "authorized_keys")
	putFixture(t, accountFile, public+" private-account-comment\n")
	before, _ := os.ReadFile(accountFile)
	hint, err := matchAuthorizedSSHKey(sshHostAccount{authorizedFile: accountFile}, *r)
	if err != nil || hint != r.Hints[0] || hint == ssh.FingerprintSHA256(key) {
		t.Fatal("failed to match an existing authorized key", err)
	}
	selected := sshPairRequest{Existing: true, PublicKey: public, ReplyTo: r.ReplyTo}
	if got, err := matchAuthorizedSSHKey(sshHostAccount{authorizedFile: accountFile}, selected); err != nil || got != hint {
		t.Fatal("failed to match the selected authorized key", err)
	}
	selected.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testSSHSigner(t).PublicKey())))
	selected.Hints = r.Hints
	if _, err := matchAuthorizedSSHKey(sshHostAccount{authorizedFile: accountFile}, selected); err == nil {
		t.Fatal("accepted a selected key absent from the account list")
	}
	after, _ := os.ReadFile(accountFile)
	if !bytes.Equal(before, after) {
		t.Fatal("changed existing account grants")
	}
	g := sshPairGrant{User: "operator", HostKey: public, Port: 22, IdentityHint: hint}
	if err := remote.grant(*r, g); err != nil {
		t.Fatal(err)
	}
	prior := copySSHMessage(t, remote, local, "approval")
	host := sshPeerHost{sshPair: local, address: "192.0.2.1"}
	args, _, err := host.pairedArgs(false, false)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(args, "-F")
	if i < 0 {
		t.Fatal("missing isolated configuration")
	}
	config, err := os.ReadFile(args[i+1])
	if err != nil || !strings.Contains(string(config), filepath.ToSlash(keypath)) {
		t.Fatal("selected a different identity", err)
	}
	if err := remote.grant(*r, sshPairGrant{Revoked: true}); err != nil {
		t.Fatal(err)
	}
	copySSHMessage(t, remote, local, "approval")
	if _, _, err := host.pairedArgs(false, false); !errors.Is(err, errSSHPairRevoked) {
		t.Fatal("revocation ignored", err)
	}
	putFixture(t, local.messagePath("approval", remote.self, local.self), string(prior))
	if _, _, err := host.pairedArgs(false, false); !errors.Is(err, errSSHPairRevoked) {
		t.Fatal("accepted replay after revocation", err)
	}
}

// The fixture answers the login challenge or a single known Git check. Its
// reply is prepared locally. No network input can execute a process.
func TestSSHNativeLogin(t *testing.T) {
	client, err := nativeSSHClient()
	if err != nil {
		t.Skip("Windows OpenSSH Client unavailable")
	}
	source, dest := testSSHPair(t), testSSHPair(t)
	source.peer, dest.peer = dest.self, source.self
	if err := source.request("", false, nil); err != nil {
		t.Fatal(err)
	}
	copySSHMessage(t, source, dest, "request")
	r, err := dest.incomingRequest()
	if err != nil || r == nil {
		t.Fatal(err)
	}
	hostKey := testSSHSigner(t)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == "operator" && strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) == r.PublicKey {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	cfg.AddHostKey(hostKey)
	record := filepath.Join(t.TempDir(), "entry.json")
	entry, _ := json.Marshal(map[string]any{"Project": map[string]any{"Folders": []map[string]string{{"ID": "fixture", "Path": t.TempDir()}}}})
	putFixture(t, record, string(entry))
	const gitMarker = "SyncworkingGit-fixture="
	gitLine, _, _ := strings.Cut(gitStatusInput(record, "fixture", gitMarker), "\n")
	psArgs := strings.Fields(gitLine)
	gitFrame, err := exec.Command("powershell.exe", psArgs[1:]...).Output()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				session, channels, requests, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer session.Close()
				go ssh.DiscardRequests(requests)
				for offer := range channels {
					if offer.ChannelType() != "session" {
						_ = offer.Reject(ssh.UnknownChannelType, "")
						continue
					}
					ch, requests, err := offer.Accept()
					if err != nil {
						return
					}
					for req := range requests {
						if req.Type != "shell" {
							_ = req.Reply(false, nil)
							continue
						}
						_ = req.Reply(true, nil)
						line, _ := bufio.NewReader(ch).ReadString('\n')
						if s, ok := strings.CutPrefix(line, "echo syncworking-"); ok && !strings.Contains(s, "\r") {
							_, _ = io.WriteString(ch, "syncworking-"+s)
						} else if line == gitLine+"\n" {
							_, _ = ch.Write(gitFrame)
						}
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						_ = ch.Close()
						break
					}
				}
			}()
		}
	}()
	g := sshPairGrant{User: "operator", Port: uint16(listener.Addr().(*net.TCPAddr).Port), HostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostKey.PublicKey())))}
	h := sshPeerHost{sshPair: source, address: "127.0.0.1"}
	for _, tc := range []struct{ user, want string }{{"operator", "authenticated"}, {"different", "permission_denied"}} {
		g.User = tc.user
		if err := dest.grant(*r, g); err != nil {
			t.Fatal(err)
		}
		copySSHMessage(t, dest, source, "approval")
		args, _, err := h.pairedArgs(false, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := checkSSHLogin(t.Context(), client, args); got != tc.want {
			t.Fatalf("native SSH returned %s, want %s", got, tc.want)
		}
		if tc.want == "authenticated" {
			result, err := runSSHGitStatus(t.Context(), client, args, record, "fixture", gitMarker)
			if err != nil || result.ExitCode != 128 || !strings.Contains(result.Output, ".git") {
				t.Fatalf("native SSH status %+v %v", result, err)
			}
		}
	}
}

func TestSSHGitStatusPowerShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell")
	}
	shell, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("Windows PowerShell unavailable")
	}
	folder := filepath.Join(t.TempDir(), "space & 'quoted' $folder")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{128, 0} {
		if i == 1 {
			if out, err := exec.Command("git", "-C", folder, "init", "-b", "main").CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			putFixture(t, filepath.Join(folder, "sample.txt"), "sample")
		}
		marker := "test-frame-"
		registration := filepath.Join(t.TempDir(), "registered.json")
		entry, err := json.Marshal(map[string]any{"Project": map[string]any{"Folders": []map[string]string{{"ID": "shared", "Path": folder}}}})
		if err != nil {
			t.Fatal(err)
		}
		putFixture(t, registration, string(entry))
		input := gitStatusInput(registration, "shared", marker)
		line, tail, _ := strings.Cut(input, "\n")
		if strings.Contains(input, "\r") || tail != "exit\n" || strings.Contains(line, folder) {
			t.Fatal("invalid shell framing")
		}
		args := strings.Fields(line)
		out, err := exec.Command(shell, args[1:]...).Output()
		if err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(string(out)), marker))
		var result agentapi.GitStatusResult
		if err != nil || json.Unmarshal(data, &result) != nil || result.ExitCode != want || result.Output == "" || (i == 1 && !strings.Contains(result.Output, "sample.txt")) {
			t.Fatalf("expected exit %s and git output, got %+v", strconv.Itoa(want), result)
		}
		cmd := exec.Command("cmd.exe", "/D", "/Q")
		cmd.Stdin = strings.NewReader(input)
		viaDefault, err := cmd.Output()
		if err != nil || !bytes.Contains(viaDefault, bytes.TrimSpace(out)) {
			t.Fatalf("Windows default shell did not return the status frame, command length %d: %v", len(line), err)
		}
	}
}
