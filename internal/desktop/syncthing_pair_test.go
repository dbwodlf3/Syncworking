package desktop

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

func TestPairCommitsDeviceAndMembershipsTogether(t *testing.T) {
	local := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	peer := strings.TrimSuffix(strings.Repeat("BBBBBBB-", 8), "-")
	project, err := projects.New("Design", []string{t.TempDir(), t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for i, folder := range project.Folders {
		project.Folders[i].Path, err = realpath.ResolveKeepingDrive(folder.Path)
		if err != nil {
			t.Fatal(err)
		}
	}
	manifest := t.TempDir()
	const address = "192.0.2.4:22001"
	type record = map[string]any
	config := func(endpoint string) record {
		devices := []record{{"deviceID": local, "name": "Studio"}}
		members := []record{{"deviceID": local, "otherField": true}}
		if endpoint != "" {
			devices = append(devices, record{"deviceID": peer, "addresses": []string{endpoint}, "compression": "metadata", "paused": false})
			members = append(members, record{"deviceID": peer, "encryptionPassword": ""})
		}
		folders := []record{{"id": project.ID + "-manifest", "path": manifest, "devices": members}}
		for _, folder := range project.Folders {
			folders = append(folders, record{"id": folder.ID, "path": folder.Path, "devices": members, "fsWatcherEnabled": true})
		}
		return record{
			"devices": devices, "folders": folders,
			"defaults": record{"device": record{"compression": "metadata"}},
			"options":  record{"otherSetting": int64(1<<60 + 17)},
			"gui":      record{"enabled": true, "tls": true},
		}
	}
	for _, tc := range []struct {
		name       string
		previous   string
		edit       func(record)
		rejectSave bool
		missing    bool
	}{
		{name: "approve"},
		{name: "change address without duplicating peer", previous: "tcp://192.0.2.1:22001", edit: func(c record) {
			c["devices"].([]record)[1]["name"] = "Existing name"
		}},
		{name: "save rejected", rejectSave: true},
		{name: "missing manifest", edit: func(c record) { c["folders"] = c["folders"].([]record)[1:] }},
		{name: "duplicate folder", edit: func(c record) {
			folders := c["folders"].([]record)
			folders[2] = folders[1]
		}},
		{name: "stale path", edit: func(c record) { c["folders"].([]record)[2]["path"] = manifest }},
		{name: "other device", edit: func(c record) { c["devices"].([]record)[0]["deviceID"] = peer }},
		{name: "encrypted storage", edit: func(c record) {
			c["folders"].([]record)[0]["devices"].([]record)[0]["encryptionPassword"] = "fixture"
		}},
		{name: "folder disappeared", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := config(tc.previous), config("tcp://"+address)
			if tc.missing {
				if err := os.Remove(project.Folders[0].Path); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Mkdir(project.Folders[0].Path, 0700); err != nil {
						t.Error(err)
					}
				})
			}
			if tc.edit != nil {
				tc.edit(before)
				if tc.previous != "" {
					tc.edit(after)
				}
			}
			want, err := json.Marshal(after)
			if err != nil {
				t.Fatal(err)
			}
			var reads, writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /rest/config":
					reads.Add(1)
					_ = json.NewEncoder(w).Encode(before)
				case "PUT /rest/config":
					writes.Add(1)
					data, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(data, want) {
						t.Errorf("unexpected pairing update: %s, %v", data, err)
					}
					if tc.rejectSave {
						http.Error(w, "private engine response", http.StatusInternalServerError)
					}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			session := &syncSession{
				client: server.Client(), url: server.URL, deviceID: local,
				projectID: project.ID, project: project, manifestDir: manifest,
			}
			invite := &invitation{expires: time.Now().Add(time.Minute), request: &AdmissionRequest{DeviceID: peer, Address: address}}
			admissions := &admissions{session: session, current: invite}
			err = admissions.decide(&syncEngine{active: session}, peer, true, "")
			if tc.rejectSave && (err == nil || strings.Contains(err.Error(), "private engine response") || !strings.Contains(err.Error(), "500")) {
				t.Fatal("expected a sanitized status error", err)
			}
			valid := !tc.missing && (tc.edit == nil || tc.previous != "")
			if reads.Load() != 1 || writes.Load() > 1 || (writes.Load() == 1) != valid {
				t.Fatalf("got %d reads and %d writes", reads.Load(), writes.Load())
			}
			approved := valid && !tc.rejectSave
			if (err == nil) != approved || (invite.decision == "approved") != approved {
				t.Fatalf("decision = %q, error = %v", invite.decision, err)
			}
		})
	}
}
