package desktop

import (
	"bytes"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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
	d.nearby = &nearbyDiscovery{}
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
	d.nearby = &nearbyDiscovery{}
	d.nearby.direct.Store(&directInbox{})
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

// Only a transfer that waits for an answer can be finished.
func TestSecretAPINamesWhatBlocksATransfer(t *testing.T) {
	d := testDesktop(t)
	d.nearby = &nearbyDiscovery{} // Another program uses the port.
	t.Cleanup(func() { d.nearby = nil })
	entry := registerAgentProject(t, d, "Workspace")
	input := map[string]string{"device_id": testSSHPair(t).self, "folder_id": entry.Project.Folders[0].ID, "name": "EXAMPLE_TOKEN"}
	refusal := func() string {
		t.Helper()
		var answer struct{ Error string }
		credentialRequest(t, d, "manage-token", "POST", "/api/v1/projects/"+entry.ID+"/secrets/send", input, http.StatusConflict, &answer)
		return answer.Error
	}
	if got := refusal(); got != "secret_inbox_unavailable" {
		t.Fatal(got)
	}
	d.nearby.direct.Store(&directInbox{})
	d.secretMu.Lock()
	defer d.secretMu.Unlock()
	if got := refusal(); got != "secret_transfer_unavailable" {
		t.Fatal(got)
	}
}

func TestSecretTransfer(t *testing.T) {
	for mode, want := range map[string]error{
		"accepted": nil, "denied": refusedSecret(http.StatusForbidden), "busy": refusedSecret(http.StatusServiceUnavailable),
		"stored-before": refusedSecret(http.StatusConflict), "stored-meanwhile": refusedSecret(http.StatusConflict),
		"disk-full": secretFailure("secret_not_stored"), "receipt-lost": errSecretUnconfirmed,
		"wrong-device": secretFailure("secret_not_stored"), "disconnected": errSecretPeer, "wrong-sender": errSecretPeer,
		"sender-left": errSecretPeerChanged, "oversized": errSecretValue,
	} {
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
				resolve: func(got secretOffer, nearby string) (secretPeer, bool) {
					resolutions++
					return secretPeer{profile: filepath.Dir(b.manifest)}, got == o && nearby == sender.self.ID && (mode != "disconnected" || resolutions == 1)
				},
				approve: func(secretOffer, secretPeer) int {
					switch mode {
					case "denied":
						return http.StatusForbidden
					case "busy":
						return http.StatusServiceUnavailable
					case "stored-before":
						return http.StatusConflict
					}
					return http.StatusOK
				},
				store: func(_ secretOffer, v []byte) error {
					switch mode {
					case "stored-meanwhile":
						return &os.PathError{Op: "link", Err: os.ErrExist}
					case "disk-full":
						return errors.New("no space left")
					}
					received <- string(v)
					if mode == "receipt-lost" {
						panic(http.ErrAbortHandler)
					}
					return nil
				},
			}
			inbox, err := listenDirectInbox(receiver, "127.0.0.1:0", box.register)
			if err != nil {
				t.Fatal(err)
			}
			defer inbox.server.Close()
			cert, _, err := issueCertificate(sender.key, x509.ExtKeyUsageClientAuth)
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
			result := deliverSecret(t.Context(), conn, filepath.Dir(a.manifest), o, func() ([]byte, error) {
				loaded = true
				switch mode {
				case "sender-left":
					return nil, errSecretPeerChanged
				case "oversized":
					return bytes.Repeat([]byte("x"), secretLimit+1), nil
				default:
					return []byte(sample), nil
				}
			})
			if loaded && slices.Contains([]string{"denied", "busy", "stored-before", "wrong-device", "wrong-sender"}, mode) {
				t.Fatal("read secret without verified acceptance")
			}
			if result != want {
				t.Fatalf("delivery result %v, want %v", result, want)
			}
			stored := mode == "accepted" || mode == "receipt-lost"
			select {
			case got := <-received:
				if !stored || got != sample {
					t.Fatal("unexpected secret stored")
				}
			default:
				if stored {
					t.Fatal("missing delivery")
				}
			}
		})
	}
}

func TestSecretDialogNamesTheTransfer(t *testing.T) {
	offer := secretOffer{Folder: "0123-01", From: "SENDER", To: "RECIPIENT", Name: "EXAMPLE_TOKEN"}
	peer := secretPeer{name: "Studio", project: "Design", folder: "Shared assets"}
	closes := time.Date(2026, time.January, 2, 13, 14, 15, 0, time.Local)
	for language, labels := range nativeTranslations {
		for sending, device := range map[bool]string{true: offer.To, false: offer.From} {
			message := labels.secret.message(offer, peer, sending, closes)
			for _, want := range []string{offer.Name, `"Design"`, `"Shared assets"`, `"Studio"`, device, offer.Folder, "13:14:15"} {
				if !strings.Contains(message, want) {
					t.Errorf("%s dialog lacks %s:\n%s", language, want, message)
				}
			}
			if strings.Contains(message, "%!") {
				t.Errorf("%s dialog is not formatted:\n%s", language, message)
			}
		}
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
	if err := d.storeSecret(o, []byte("replace")); !errors.Is(err, os.ErrExist) {
		t.Fatal("replaced existing value", err)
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
