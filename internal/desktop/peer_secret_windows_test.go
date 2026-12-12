package desktop

import (
	"bytes"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/windows"
)

func TestSecretMCP(t *testing.T) {
	d := testDesktop(t)
	entry := registerAgentProject(t, d, "Workspace")
	folder := entry.Project.Folders[0]
	d.nearby = &nearbyDiscovery{direct: &directInbox{}}
	t.Cleanup(func() { d.nearby = nil })
	for _, client := range []*mcp.ClientSession{mcpSession(t, d, t.TempDir(), "-manage"), mcpSession(t, d, folder.Path, "-folder-id", folder.ID)} {
		list, err := client.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tool := range list.Tools {
			if tool.Name == "send_peer_secret" {
				found = true
			}
		}
		if !found {
			t.Fatal("secret tool unavailable")
		}
	}
}

func TestSecretAPIRejectsRawValues(t *testing.T) {
	d := testDesktop(t)
	d.nearby = &nearbyDiscovery{direct: &directInbox{}}
	t.Cleanup(func() { d.nearby = nil })
	entry := registerAgentProject(t, d, "Workspace")
	route := "/api/v1/projects/" + entry.ID + "/secrets/send"
	input := map[string]string{"device_id": testSSHPair(t).self, "folder_id": entry.Project.Folders[0].ID, "name": "EXAMPLE_TOKEN"}
	taskRequest(t, d, "POST", route, input, http.StatusForbidden, nil)
	credentialRequest(t, d, "manage-token", "POST", route, input, http.StatusConflict, nil)
	input["value"] = "fixture"
	credentialRequest(t, d, "manage-token", "POST", route, input, http.StatusBadRequest, nil)
	delete(input, "value")
	input["name"] = "../elsewhere"
	credentialRequest(t, d, "manage-token", "POST", route, input, http.StatusBadRequest, nil)
}

func TestSecretTransfer(t *testing.T) {
	for _, mode := range []string{"accepted", "denied", "wrong-device", "disconnected", "wrong-sender", "sender-left", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			a, b := testSSHPair(t), testSSHPair(t)
			sender, err := newNearbyDiscovery(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			receiver, err := newNearbyDiscovery(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			lan.ReadPresence(sender.announcement(now, directCapability), func(fields []string) { receiver.acceptFrom(fields, now, "127.0.0.1") })
			o := secretOffer{a.project, a.project + "-test", a.self, b.self, "EXAMPLE_TOKEN"}
			if mode == "wrong-device" {
				o.To = testSSHPair(t).self
			}
			if mode == "wrong-sender" {
				o.From = testSSHPair(t).self
			}
			received := make(chan string, 1)
			resolutions := 0
			box := secretInbox{
				resolve: func(got secretOffer, nearby, ip string) (secretPeer, bool) {
					resolutions++
					return secretPeer{profile: filepath.Dir(b.manifest)}, got == o && nearby == sender.self.ID && ip == "127.0.0.1" && (mode != "disconnected" || resolutions == 1)
				},
				approve: func(secretOffer, secretPeer) bool { return mode != "denied" },
				store:   func(_ secretOffer, v []byte) error { received <- string(v); return nil },
			}
			inbox, err := listenDirectInbox(receiver, "127.0.0.1:0", box.register)
			if err != nil {
				t.Fatal(err)
			}
			defer inbox.server.Close()
			cert, _, err := issueCertificate(sender.key, now.Add(time.Hour), x509.ExtKeyUsageClientAuth)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := dialDirectInbox(inbox.server.Addr, receiver.self.ID, cert)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			const sample = "example 한글\nsecond line"
			loaded := false
			ok := deliverSecret(t.Context(), conn, filepath.Dir(a.manifest), o, func() []byte {
				loaded = true
				switch mode {
				case "sender-left":
					return nil
				case "oversized":
					return bytes.Repeat([]byte("x"), secretLimit+1)
				default:
					return []byte(sample)
				}
			})
			if loaded && (mode == "denied" || mode == "wrong-device" || mode == "wrong-sender") {
				t.Fatal("read secret without verified acceptance")
			}
			if ok != (mode == "accepted") {
				t.Fatalf("unexpected delivery result %v", ok)
			}
			select {
			case got := <-received:
				if !ok || got != sample {
					t.Fatal("unexpected secret stored")
				}
			default:
				if ok {
					t.Fatal("missing delivery")
				}
			}
		})
	}
}

func TestSecretStorage(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LocalAppData", local)
	d := testDesktop(t)
	entry := registerAgentProject(t, d, "Workspace")
	o := secretOffer{Folder: entry.Project.Folders[0].ID, Name: "Example_Token"}
	sample := []byte(strings.Repeat("fixture", 8))
	if err := d.storeSecret(o, sample); err != nil {
		t.Fatal(err)
	}
	if err := d.storeSecret(o, []byte("replace")); err == nil {
		t.Fatal("replaced existing value")
	}
	data, err := os.ReadFile(filepath.Join(local, "Syncworking", "secrets", o.Folder, "env-EXAMPLE_TOKEN.dpapi"))
	if err != nil || bytes.Contains(data, sample) {
		t.Fatal("missing or unprotected file", err)
	}
	in := windows.DataBlob{Data: &data[0], Size: uint32(len(data))}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		t.Fatal(err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	if !bytes.Equal(unsafe.Slice(out.Data, out.Size), sample) {
		t.Fatal("round trip failed")
	}
	t.Setenv("LocalAppData", entry.Project.Folders[0].Path)
	if err := d.storeSecret(o, sample); err == nil {
		t.Fatal("wrote into a shared folder")
	}
}
