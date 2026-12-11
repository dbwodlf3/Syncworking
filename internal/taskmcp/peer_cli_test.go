package taskmcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

func TestPeerCLIUsesBoundSSHFolder(t *testing.T) {
	peers := agentapi.DesktopPeers{Peers: []agentapi.DesktopPeer{{DeviceID: "one", Name: "Studio"}, {DeviceID: "two", Name: "studio"}}}
	if _, err := namedSSHDevice(peers, "Studio"); err == nil {
		t.Fatal("ambiguous peer accepted")
	}
	if got, err := namedSSHDevice(peers, "two"); err != nil || got != "two" {
		t.Fatal("explicit ID failed", err)
	}
	peers.Peers = append(peers.Peers, agentapi.DesktopPeer{DeviceID: "studio", Name: "Third"})
	if got, err := namedSSHDevice(peers, "Studio"); err != nil || got != "studio" {
		t.Fatal("display names hid an explicit device ID", err)
	}
	offline := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	peers.Peers[0].Name = offline
	if _, err := namedSSHDevice(peers, strings.ToLower(offline)); err == nil {
		t.Fatal("a display name substituted for a disconnected device ID")
	}
	folder := "/projects/project/folders/shared"
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+folder+"/ssh/check_peer_ssh", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Query().Get("workspace") == "" {
			t.Error("missing workspace credential")
		}
		json.NewEncoder(w).Encode(agentapi.PeerSSHStatus{Login: "authenticated", Status: "ready"})
	})
	mux.HandleFunc("POST "+folder+"/ssh/get_peer_git_status", func(w http.ResponseWriter, r *http.Request) {
		var body agentapi.PeerSSH
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.DeviceID != "two" {
			t.Error("incorrect target")
		}
		json.NewEncoder(w).Encode(agentapi.GitStatusResult{ExitCode: 128, Output: "missing checkout"})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	c := connection{client: server.Client(), base: server.URL, folderPath: folder, workspace: t.TempDir(), token: "fixture"}
	var stdout, stderr bytes.Buffer
	code, err := c.peerCLIAction(t.Context(), "git-status", "two", &stdout, &stderr)
	if err != nil || code != 128 || stdout.String() != "missing checkout\n" || stderr.Len() != 0 {
		t.Fatalf("CLI returned %d %q %v", code, stdout.String(), err)
	}
}
