package taskmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
)

// The first check asks for approval. The next one never answers.
type stalledApproval struct{ checks int }

func (p *stalledApproval) RoundTrip(r *http.Request) (*http.Response, error) {
	p.checks++
	if p.checks == 1 {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"login":"awaiting_approval"}`))}, nil
	}
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestPeerApprovalDeadlineIncludesPendingCheck(t *testing.T) {
	state := t.TempDir()
	startApp(t, state, http.NewServeMux())
	c := testConnection(t, state, agentapi.ManagementTokenFile)
	if _, err := c.bind(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.api.client.CloseIdleConnections()
	synctest.Test(t, func(t *testing.T) {
		check := func(limit time.Duration) error {
			t.Helper()
			c.api.client.Transport = new(stalledApproval)
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			start := time.Now()
			_, err := c.peerCLIAction(ctx, "git-status", "two", io.Discard, io.Discard)
			if elapsed := time.Since(start); elapsed != min(limit, 2*time.Minute) {
				t.Fatalf("waited %s with a %s caller deadline", elapsed, limit)
			}
			return err
		}
		if err := check(3 * time.Minute); err == nil || !strings.Contains(err.Error(), "approval is still pending") {
			t.Errorf("lost the approval timeout: %v", err)
		}
		if err := check(time.Second); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("lost the caller's earlier deadline: %v", err)
		}
	})
}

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
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+testFolder+"/ssh/check_peer_ssh", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(agentapi.PeerSSHStatus{Login: "authenticated", Status: "ready"})
	})
	mux.HandleFunc("POST "+testFolder+"/ssh/get_peer_git_status", func(w http.ResponseWriter, r *http.Request) {
		var body agentapi.PeerSSH
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.DeviceID != "two" {
			t.Error("incorrect target")
		}
		json.NewEncoder(w).Encode(agentapi.GitStatusResult{ExitCode: 128, Output: "missing checkout"})
	})
	state := t.TempDir()
	startApp(t, state, mux)
	c := testConnection(t, state, agentapi.ManagementTokenFile)
	var stdout, stderr bytes.Buffer
	code, err := c.peerCLIAction(t.Context(), "git-status", "two", &stdout, &stderr)
	if err != nil || code != 128 || stdout.String() != "missing checkout\n" || stderr.Len() != 0 {
		t.Fatalf("CLI returned %d %q %v", code, stdout.String(), err)
	}
}
