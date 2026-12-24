//go:build !headless

package desktop

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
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

// connectPeer lets the engine report a device with a direct LAN connection.
func connectPeer(fake *fakeEngine, device string) {
	fake.devices = append(fake.devices, map[string]any{"deviceID": device, "name": "Studio"})
	others := fake.Config.Handler
	fake.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/system/connections" {
			others.ServeHTTP(w, r)
			return
		}
		link := map[string]any{"connected": true, "type": "tcp-client", "address": "169.254.24.8:22000"}
		_ = json.NewEncoder(w).Encode(map[string]any{"connections": map[string]any{device: link}})
	})
}

func TestSSHRequestDecisions(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	session := openFakeSession(t, d, fake, entry).engine.active
	session.deviceID = createDeviceIdentity(t, session.manifestDir)
	client := testSSHPair(t)
	client.project, client.peer = entry.Project.ID, session.deviceID
	receiver := sshPair{project: client.project, self: session.deviceID, peer: client.self, manifest: session.manifestDir}
	connectPeer(fake, client.self)

	home, hostKey := t.TempDir(), filepath.Join(t.TempDir(), "host.pub")
	putFixture(t, hostKey, string(ssh.MarshalAuthorizedKey(testSSHSigner(t).PublicKey())))
	account := sshHostAccount{login: "operator", home: home, publicHostFile: hostKey}
	d.sshAccount = func() (sshHostAccount, error) { return account, nil }
	service := &WindowService{Desktop: d}
	list := authorizedKeysPath(home)
	authorized := func() bool {
		t.Helper()
		data, err := os.ReadFile(list)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(strings.Split(string(data), "\n"), func(line string) bool {
			return strings.HasPrefix(line, managedKeyOptions) && strings.HasSuffix(line, receiver.keyComment())
		})
	}
	ask := func() *SSHApprovalPreview {
		t.Helper()
		if err := client.request("", true, nil); err != nil {
			t.Fatal(err)
		}
		copySSHMessage(t, client, receiver, "request")
		preview, err := service.PeerSSHApproval(entry.ID, client.self)
		if err != nil || preview == nil {
			t.Fatal("the request is not shown", err)
		}
		return preview
	}
	approve := func() {
		t.Helper()
		if err := service.ApprovePeerSSH(entry.ID, client.self, ask().RequestID, false); err != nil || !authorized() {
			t.Fatal("approval gives no access", err)
		}
	}

	account.administrator = true
	preview := ask()
	profile, err := client.profile()
	if err != nil || preview.PublicKey != profile.Request.PublicKey || !strings.Contains(preview.AuthorizeCommand, receiver.keyLine(preview.PublicKey)) || !preview.SetupNeeded {
		t.Fatalf("an administrator cannot register the key: %+v, %v", preview, err)
	}
	account.administrator = false
	putFixture(t, filepath.Join(d.root, sshHostPortFile), "2222")
	if preview = ask(); preview.AuthorizeCommand != "" || preview.SetupNeeded {
		t.Fatalf("the app registers this key itself: %+v", preview)
	}
	approve()

	// The other PC asks again, which replaces its earlier approval.
	declined := ask().RequestID
	if err := service.DeclinePeerSSH(entry.ID, client.self, declined); err != nil {
		t.Fatal(err)
	}
	if preview, err := service.PeerSSHApproval(entry.ID, client.self); err != nil || preview != nil || authorized() {
		t.Fatal("a declined device keeps its access or its request", err)
	}
	copySSHMessage(t, receiver, client, "approval")
	if profile, err = client.profile(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.approved(profile); profile.Request.id() != declined || !errors.Is(err, errSSHPairRevoked) {
		t.Fatal("the other PC keeps waiting", err)
	}

	// A key list that cannot be changed must not protect access to the project.
	approve()
	data, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, list, string(data)+strings.Repeat("#", 1<<20))
	fake.sent()
	remains := func(err error) {
		t.Helper()
		if string(MarshalError(err)) != `{"code":"ssh-key-remains"}` || !strings.Contains(err.Error(), list) || !strings.Contains(err.Error(), receiver.keyComment()) {
			t.Fatalf("the remaining key is not explained: %v", err)
		}
	}
	_, err = d.RevokeGuest(entry.ID, client.self)
	remains(err)
	if !slices.Contains(fake.sent(), "DELETE config/devices/"+client.self) {
		t.Fatal("the device keeps its access to the project")
	}
	putFixture(t, list, string(data))
	if err := service.RevokePeerSSH(entry.ID, client.self); err != nil || authorized() || d.grantsSSH(entry) {
		t.Fatal("could not withdraw the key later", err)
	}

	approve()
	putFixture(t, list, string(data)+strings.Repeat("#", 1<<20))
	delete(d.sessions, entry.ID)
	if state, err := d.Status(entry.ID); err != nil || !state.SSHApproved {
		t.Fatalf("nobody learns that a device may sign in here: %+v, %v", state, err)
	}
	remains(d.RemoveProject(entry.ID))
	if _, err := d.registry().Read(entry.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the project is still registered", err)
	}
}

func TestAdministratorKeyCommand(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell")
	}
	data := t.TempDir()
	path := filepath.Join(data, "ssh", "administrators_authorized_keys")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// The file gets its rights from the folder, as in that of OpenSSH. Not every
	// temporary folder has some to pass on.
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("icacls.exe", filepath.Dir(path), "/grant", "*"+account.Uid+":(OI)(CI)F").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	owner := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testSSHSigner(t).PublicKey()))) + " owner"
	putFixture(t, path, owner) // Without a final line break.
	pair := sshPair{project: strings.Repeat("a", 32), peer: testDeviceID("B")}
	public := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testSSHSigner(t).PublicKey())))
	cmd := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", pair.authorizeAdministratorKey(public)+"; exit $LASTEXITCODE")
	cmd.Env = append(os.Environ(), "ProgramData="+data)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	access, err := exec.Command("icacls.exe", path).Output()
	if err != nil || strings.Count(string(access), ":(") != 2 || strings.Count(string(access), ":(F)") != 2 {
		t.Fatalf("others can change the list: %s, %v", access, err)
	}
	// The owner of the file may give itself access again.
	if out, err := exec.Command("icacls.exe", path, "/reset").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got, err := os.ReadFile(path)
	if err != nil || !slices.Equal(strings.Fields(string(got)), strings.Fields(owner+"\n"+pair.keyLine(public))) || !strings.HasPrefix(string(got), owner+"\r\n") {
		t.Fatalf("key list %q, %v", got, err)
	}
}
