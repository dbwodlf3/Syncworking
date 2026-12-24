package desktop

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestMCPPeerDesktop(t *testing.T) {
	switch os.Getenv("SYNCWORKING_TEST_VIEWER") {
	case "ready":
		return
	case "setup":
		os.Exit(1)
	case "1":
		var closeWindow [1]byte
		_, _ = io.ReadFull(os.Stdin, closeWindow[:])
		return
	}
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), sessions: make(map[string]*App)}
	entry := registerAgentProject(t, d, "Workspace")
	device := strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-")
	other := strings.TrimSuffix(strings.Repeat("BBBBBBB-", 8), "-")
	const host = "169.254.24.8"
	type link struct {
		Connected bool
		Type      string
		Address   string
	}
	direct := link{true, "tcp-client", host + ":22000"}
	var links atomic.Value
	var revoked, failing atomic.Bool
	links.Store(map[string]link{device: direct})
	syncthing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			http.Error(w, "", http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/rest/system/connections":
			_ = json.NewEncoder(w).Encode(map[string]any{"connections": links.Load()})
		case "/rest/config/devices":
			devices := []map[string]any{{"deviceID": other}}
			if !revoked.Load() {
				devices = append(devices, map[string]any{"deviceID": device, "name": "Studio", "addresses": []string{"tcp://192.0.2.1:22003"}})
			}
			_ = json.NewEncoder(w).Encode(devices)
		case "/rest/config/devices/" + device:
			if r.Method != http.MethodDelete {
				t.Errorf("unexpected device method %s", r.Method)
			}
			revoked.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer syncthing.Close()
	done := make(chan struct{})
	session := &syncSession{url: syncthing.URL, client: syncthing.Client(), manifestDir: t.TempDir(), done: done}
	app := &App{active: &entry, engine: &syncEngine{active: session}}
	d.sessions[entry.ID] = app
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	t.Cleanup(func() { writer.Close() })
	var starts atomic.Int32
	var probeStatus string
	d.peerViewer = func(ctx context.Context, address, action string) (*exec.Cmd, error) {
		if address != host {
			t.Errorf("viewer received %q, want live peer address", address)
		}
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestMCPPeerDesktop$")
		if action == "list" {
			if probeStatus == "install" {
				return nil, errMoonlightMissing
			}
			cmd.Env = append(os.Environ(), "SYNCWORKING_TEST_VIEWER="+probeStatus)
			return cmd, nil
		}
		starts.Add(1)
		cmd.Env = append(os.Environ(), "SYNCWORKING_TEST_VIEWER=1")
		cmd.Stdin = reader
		return cmd, nil
	}
	for _, status := range []string{"install", "setup", "ready"} {
		probeStatus = status
		if got, err := d.PeerDesktopStatus(entry.ID, device); got != status || err != nil {
			t.Fatalf("peer status %q, got %q, %v", status, got, err)
		}
	}
	api := "/api/v1/projects/" + entry.ID + "/desktop/open"
	taskRequest(t, d, "POST", api, map[string]string{"device_id": device}, http.StatusForbidden, nil)
	credentialRequest(t, d, "manage-token", "POST", api, map[string]string{"device_id": device, "address": host}, http.StatusBadRequest, nil)
	client := mcpSession(t, d, t.TempDir(), "-manage")
	var detail agentProjectState
	mcpCall(t, client, "get_project", map[string]string{"project_id": entry.ID}, &detail)
	if !slices.ContainsFunc(detail.Sync.Peers, func(p Peer) bool { return p.ID == device && p.DirectLAN }) {
		t.Fatal("live LAN peer missing from get_project")
	}
	args := map[string]string{"project_id": entry.ID, "device_id": device}
	var first, again PeerDesktopWindow
	folder := entry.Project.Folders[0].ID
	folderDir := entry.Project.Folders[0].Path
	folderClient := mcpSession(t, d, folderDir, "-folder-id", folder)
	if steps := folderClient.InitializeResult().Instructions; !strings.Contains(steps, "open_peer_desktop") ||
		strings.Contains(steps, "get_peer_git_status") != d.supportsPeerSSH() {
		t.Fatal("installed connector guidance does not match its peer tools")
	}
	var desktops agentapi.DesktopPeers
	mcpCall(t, folderClient, "list_peer_desktops", struct{}{}, &desktops)
	if len(desktops.Peers) != 1 || desktops.Peers[0].DeviceID != device || desktops.Peers[0].Name != "Studio" {
		t.Fatalf("direct desktops before any worker offer: %+v", desktops)
	}
	directArgs := map[string]string{"device_id": device}
	folderAPI := "/api/v1/projects/" + entry.ID + "/folders/" + folder + "/desktop/open_peer_desktop?workspace="
	folderArgs := map[string]any{"device_id": device, "min_resources": map[string]int{"available_memory_mib": 100}}
	taskRequest(t, d, "POST", folderAPI+url.QueryEscape(folderDir), folderArgs, http.StatusForbidden, nil)
	credentialRequest(t, d, "manage-token", "POST", folderAPI+url.QueryEscape(t.TempDir()), folderArgs, http.StatusForbidden, nil)
	credentialRequest(t, d, "manage-token", "POST", folderAPI+url.QueryEscape(folderDir), map[string]string{"device_id": device, "ready_folder_id": folder}, http.StatusBadRequest, nil)
	rejectedTool(t, folderClient, "open_peer_desktop", folderArgs)
	guarded := map[string]any{"project_id": entry.ID, "device_id": device, "ready_folder_id": folder, "min_resources": map[string]int{"available_memory_mib": 100}}
	rejectedTool(t, client, "open_peer_desktop", guarded)
	directory := d.projectManifestDir(entry)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	owner, err := projects.NewChangeID()
	if err != nil {
		t.Fatal(err)
	}
	writeCapacity := func(id, service, slot string, memory uint64) {
		t.Helper()
		now := time.Now().UTC()
		w := handoff.Worker{ID: strings.Repeat(id, 32), DeviceID: device, Service: service, Available: true, UpdatedAt: now,
			ExecutionSlot: slot, Resources: &hostload.Snapshot{SampledAt: now, AvailableMemoryMiB: &memory}}
		if err := manifest.Write(filepath.Join(directory, "worker-"+folder+"."+w.ID+".json"), map[string]any{"owner": owner, "value": w}); err != nil {
			t.Fatal(err)
		}
	}
	writeCapacity("2", handoff.Review, "idle", 200)
	writeCapacity("1", handoff.Verify, "busy", 200)
	rejectedTool(t, client, "open_peer_desktop", guarded)
	writeCapacity("1", handoff.Verify, "idle", 50)
	rejectedTool(t, client, "open_peer_desktop", guarded)
	rejectedTool(t, folderClient, "open_peer_desktop", folderArgs)
	writeCapacity("1", handoff.Verify, "idle", 200)
	probeStatus = "setup"
	rejectedTool(t, folderClient, "open_peer_desktop", folderArgs)
	probeStatus = "ready"
	mcpCall(t, folderClient, "open_peer_desktop", folderArgs, &first)
	writeCapacity("1", handoff.Verify, "busy", 200)
	mcpCall(t, client, "open_peer_desktop", guarded, &again)
	if first.PID <= 0 || first.Reused || first.Viewer != "Moonlight" || !again.Reused || again.PID != first.PID {
		t.Fatalf("initial and existing viewers: %+v, %+v", first, again)
	}
	// A status request that fails says nothing about the peer.
	failing.Store(true)
	if err := app.refresh(); err == nil {
		t.Fatal("the engine did not fail")
	}
	rejectedTool(t, client, "open_peer_desktop", args)
	failing.Store(false)
	mcpCall(t, client, "open_peer_desktop", args, &again)
	if !again.Reused || again.PID != first.PID {
		t.Fatalf("a failed status request closed the viewer: %+v", again)
	}
	waitForExit := func(pid int) {
		t.Helper()
		awaitPeerFor(t, 5*time.Second, "viewer process to exit", func() bool {
			app.mu.Lock()
			defer app.mu.Unlock()
			return len(app.viewers) == 0 && process.Exited(pid)
		})
	}
	links.Store(map[string]link{device: {true, "tcp-client", "169.254.24.9:22000"}})
	// A live viewer must disconnect on the monitor tick without another open request.
	if err := app.refresh(); err != nil {
		t.Fatal(err)
	}
	waitForExit(first.PID)
	for _, invalid := range []map[string]link{
		{},
		{device: {false, "tcp-client", direct.Address}},
		{device: {true, "relay-client", direct.Address}},
		{device: {true, "tcp-server", "127.0.0.1:22000"}},
		{device: direct, other: direct},
	} {
		links.Store(invalid)
		rejectedTool(t, client, "open_peer_desktop", args)
		rejectedTool(t, folderClient, "open_peer_desktop", directArgs)
		rejectedTool(t, client, "check_peer_ssh", args)
		rejectedTool(t, folderClient, "check_peer_ssh", directArgs)
	}
	links.Store(map[string]link{device: direct})
	revoked.Store(true)
	mcpCall(t, folderClient, "list_peer_desktops", struct{}{}, &desktops)
	if len(desktops.Peers) != 0 {
		t.Fatal("revoked desktop was still discoverable")
	}
	rejectedTool(t, client, "open_peer_desktop", args)
	rejectedTool(t, folderClient, "open_peer_desktop", folderArgs)
	rejectedTool(t, client, "check_peer_ssh", args)
	rejectedTool(t, folderClient, "check_peer_ssh", directArgs)
	if starts.Load() != 1 {
		t.Fatal("duplicate or rejected request launched another viewer")
	}
	if _, err := d.PairPeerDesktop(entry.ID, device); err == nil {
		t.Fatal("pairing started for a revoked peer")
	}
	revoked.Store(false)
	pair, err := d.PairPeerDesktop(entry.ID, device)
	if err != nil || !pair.Pairing || pair.Reused {
		t.Fatalf("pairing window: %+v, %v", pair, err)
	}
	mcpCall(t, client, "open_peer_desktop", args, &again)
	if !again.Pairing || !again.Reused || again.PID != pair.PID || starts.Load() != 2 {
		t.Fatal("opening the peer did not reuse its pairing window")
	}
	rejectedTool(t, folderClient, "open_peer_desktop", directArgs)
	if _, err := writer.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	waitForExit(again.PID)
	if err := os.Remove(filepath.Join(directory, "worker-"+folder+"."+strings.Repeat("1", 32)+".json")); err != nil {
		t.Fatal(err)
	}
	rejectedTool(t, folderClient, "open_peer_desktop", map[string]any{"device_id": device, "if_ready": true})
	mcpCall(t, folderClient, "open_peer_desktop", directArgs, &again)
	if _, err := app.RevokeGuest(device); err != nil {
		t.Fatal(err)
	}
	waitForExit(again.PID)
	revoked.Store(false)
	mcpCall(t, client, "open_peer_desktop", args, &again)
	close(done)
	app.Stop()
	waitForExit(again.PID)
}

func TestPeerDesktopMoonlightCommand(t *testing.T) {
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	programs := t.TempDir()
	t.Setenv("ProgramFiles", programs)
	t.Setenv("ProgramW6432", "")
	t.Setenv("ProgramFiles(x86)", "")
	const host = "192.0.2.2"
	if _, err := d.moonlightCommand(t.Context(), host, "stream"); err == nil {
		t.Fatal("missing Moonlight accepted")
	}
	dir := filepath.Join(programs, "Moonlight Game Streaming")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "Moonlight.exe")
	putFixture(t, path, "stand-in")
	cmd, err := d.moonlightCommand(t.Context(), host, "stream")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != path || cmd.Dir != dir || !slices.Equal(cmd.Args[1:], []string{"stream", host, "Desktop", "--display-mode", "windowed", "--absolute-mouse", "--no-quit-after"}) {
		t.Fatalf("unexpected viewer command: %v in %s", cmd.Args, cmd.Dir)
	}
	for _, action := range []string{"list", "pair"} {
		cmd, err := d.moonlightCommand(t.Context(), host, action)
		if err != nil || cmd.Path != path || !slices.Equal(cmd.Args[1:], []string{action, host}) {
			t.Fatalf("unexpected %s command: %v, %v", action, cmd, err)
		}
	}
	entry := registerAgentProject(t, d, "Shared directory")
	entry.Project.Folders[0].Path = dir
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	if _, err := d.moonlightCommand(t.Context(), host, "pair"); err == nil {
		t.Fatal("launched the viewer from a shared folder")
	}
}
