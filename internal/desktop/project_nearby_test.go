package desktop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestDirectInviteChecksCurrentProjectMembership(t *testing.T) {
	memberID := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	otherID := strings.TrimSuffix(strings.Repeat("BBBBBBB-", 8), "-")
	nearbyID := strings.Repeat("a", 64)
	expires := time.Now().Add(time.Hour)
	presence := nearbyPresence{name: "Studio PC", address: "127.0.0.1", expires: expires, directExpires: expires}
	discovery := &nearbyDiscovery{online: map[string]nearbyPresence{nearbyID: presence}}
	type deviceConfig struct{ DeviceID, Name string }
	var connected, revoked atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/config/devices":
			members := []deviceConfig{{memberID, "Editing desk"}}
			if revoked.Load() {
				members = []deviceConfig{{otherID, "Studio PC"}}
			}
			_ = json.NewEncoder(w).Encode(members)
		case "/rest/system/connections":
			_ = json.NewEncoder(w).Encode(map[string]any{"connections": map[string]any{memberID: map[string]any{"connected": connected.Load()}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	session := &syncSession{projectID: "first", deviceID: "host", manifestDir: t.TempDir(), url: api.URL, client: api.Client(), nearby: discovery}
	if err := session.writeNearbyTag(memberID, nearbyID); err != nil {
		t.Fatal(err)
	}
	sent := &invitation{expires: time.Now().Add(time.Hour), direct: &SentInvitation{DeviceID: "already-sent"}}
	host := &App{active: &projects.Entry{Role: "host"}, engine: &syncEngine{active: session}}
	host.invite.current = sent
	desktop := &Desktop{nearby: discovery, sessions: map[string]*App{"first": host}}
	send := func(want string) {
		t.Helper()
		if err := desktop.SendDirectInvitation("first", nearbyID); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
		if host.invite.current != sent || host.invite.sent() == nil {
			t.Fatal("membership check disturbed the outstanding invitation")
		}
	}
	send("보낸 초대를 취소") // Its app is discoverable, but it could have disconnected the project.
	connected.Store(true)
	send("이미 이 프로젝트")
	session.projectID = "other"
	send("보낸 초대를 취소") // Even a copied record cannot identify this device in another project.
	session.projectID = "first"
	revoked.Store(true) // The remaining member has the same name as the nearby PC.
	send("보낸 초대를 취소")
}

func TestLegacyNearbyMembershipUsesOnlyAnUnambiguousLiveAddress(t *testing.T) {
	deviceID := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	otherID := strings.TrimSuffix(strings.Repeat("BBBBBBB-", 8), "-")
	address := "192.0.2.8"
	first := nearbyPresence{address: address, expires: time.Now().Add(time.Hour)}
	discovery := &nearbyDiscovery{online: map[string]nearbyPresence{"first": first}}
	session := &syncSession{projectID: "project", manifestDir: t.TempDir(), nearby: discovery}
	peer := Peer{ID: deviceID, Address: "tcp://192.0.2.8:22001", connectedIP: address}
	check := func(want string, peers ...Peer) {
		t.Helper()
		session.identifyPeers(peers, nil)
		if peers[0].NearbyID != want {
			t.Fatalf("want nearby ID %q, got %q", want, peers[0].NearbyID)
		}
	}
	check("", peer, Peer{ID: otherID, connectedIP: address})
	discovery.online["second"] = first
	check("", peer)
	discovery.online["second"] = nearbyPresence{address: address, expires: time.Now().Add(-time.Minute)}
	peer.connectedIP = ""
	check("", peer)
	peer.connectedIP = address
	check("first", peer)
	peer.connectedIP = ""
	discovery.online["first"] = nearbyPresence{address: "192.0.2.9", expires: first.expires}
	discovery.online["replacement"] = first
	check("first", peer)
	delete(discovery.online, "first")
	check("", peer)
	// A Linux agent has no discovery and can share the address of a PC that has.
	agent := Peer{ID: otherID, connectedIP: address}
	engine := &syncEngine{active: &syncSession{projectID: "project", project: projects.Project{ID: "project"}, deviceID: otherID, manifestDir: session.manifestDir}}
	if err := engine.publishDeviceMetadata(); err != nil {
		t.Fatal(err)
	}
	check("", agent)
}
