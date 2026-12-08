package desktop

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestConfiguredSSHPort(t *testing.T) {
	profile := t.TempDir()
	directory := filepath.Join(profile, "manifest")
	if err := os.Mkdir(directory, 0700); err != nil {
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
	putFixture(t, filepath.Join(profile, "key.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})))
	putFixture(t, filepath.Join(profile, "cert.pem"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: identity.Certificate[0]})))
	session := &syncSession{manifestDir: directory, projectID: "first", deviceID: activityDeviceID(identity.Certificate[0])}
	root := t.TempDir()
	if err := session.publishSSHPort(root); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
		t.Fatal("published SSH without host setup")
	}
	putFixture(t, filepath.Join(root, sshHostPortFile), "2222")
	if err := session.publishSSHPort(root); err != nil || session.configuredSSHPort(session.deviceID) != 2222 {
		t.Fatal("configured port unavailable", err)
	}
	name := filepath.Join(directory, "ssh-port-"+session.deviceID+".json")
	var saved sshPortRecord
	if ok, err := manifest.Read(name, &saved); !ok || err != nil {
		t.Fatal(err)
	}
	otherID := strings.TrimSuffix(strings.Repeat("BBBBBBB-", 8), "-")
	if err := manifest.Write(filepath.Join(directory, "ssh-port-"+otherID+".json"), saved); err != nil {
		t.Fatal(err)
	}
	if session.configuredSSHPort(otherID) != 0 {
		t.Fatal("accepted another device's signature")
	}
	session.projectID = "second"
	if session.configuredSSHPort(session.deviceID) != 0 {
		t.Fatal("accepted another project's signature")
	}
	session.projectID = "first"
	for _, r := range []sshPortRecord{{Port: 1234}, {Port: 1234, deviceSignature: saved.deviceSignature}} {
		if err := manifest.Write(name, r); err != nil || session.configuredSSHPort(session.deviceID) != 0 {
			t.Fatal("accepted an unsigned or tampered port", err)
		}
	}
	if err := session.publishSSHPort(root); err != nil || session.configuredSSHPort(session.deviceID) != 2222 {
		t.Fatal("could not restore the host's configuration", err)
	}
}

func TestSSHIdentificationProbe(t *testing.T) {
	for _, tc := range []struct{ banner, status string }{
		{"SSH-2.0-OpenSSH_fixture\r\n", "ready"}, {"notice\r\nSSH-1.99-test comment\r\n", "ready"},
		{"HTTP/1.1 200 OK\r\n", "no_ssh_banner"}, {"SSH-2.0-\r\n", "no_ssh_banner"},
		{"SSH-2.0-test\x00\r\n", "no_ssh_banner"}, {"SSH-2.0-" + strings.Repeat("x", 256) + "\r\n", "no_ssh_banner"},
		{strings.Repeat("x", 4096) + "\nSSH-2.0-test\r\n", "no_ssh_banner"},
	} {
		server, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			conn, err := server.Accept()
			if err == nil {
				defer conn.Close()
				_, _ = io.WriteString(conn, tc.banner)
			}
		}()
		endpoint := server.Addr().String()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		got := probeSSH(ctx, endpoint)
		server.Close()
		cancel()
		if got != tc.status {
			t.Fatalf("identification result %q, want %q", got, tc.status)
		}
		ctx, cancel = context.WithTimeout(t.Context(), 4*time.Second)
		got = probeSSH(ctx, endpoint)
		cancel()
		if got != "refused" {
			t.Fatalf("closed port result %q", got)
		}
	}
}

func TestProjectSSHProbeAccess(t *testing.T) {
	d := testDesktop(t)
	entry := registerAgentProject(t, d, "Workspace")
	route := "/api/v1/projects/" + entry.ID + "/ssh/check"
	input := map[string]string{"device_id": strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")}
	taskRequest(t, d, "POST", route, input, http.StatusForbidden, nil)
	credentialRequest(t, d, "manage-token", "POST", route, input, http.StatusConflict, nil)
	input["address"] = "192.0.2.1"
	credentialRequest(t, d, "manage-token", "POST", route, input, http.StatusBadRequest, nil)
}
