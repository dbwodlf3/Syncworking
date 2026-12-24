package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/sys/unix"
)

func TestLinuxAgentsJoinSyncAndResume(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING to a Syncthing 2.x executable")
	}
	ports := &Desktop{library: t.TempDir()}
	host := testApp(t, "manager", ports)
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "initial"), []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := createSessionProject(host, "Cloud", []string{source}, binary); err != nil {
		t.Fatal(err)
	}
	template := testIgnoreTemplate(t)
	logger := log.New(io.Discard, "", 0)
	type worker struct {
		options AgentOptions
		done    chan error
		stop    context.CancelFunc
		id      string
		folder  string
	}
	start := func(w *worker) {
		ctx, cancel := context.WithCancel(t.Context())
		w.stop = cancel
		w.done = make(chan error, 1)
		go func() { w.done <- RunAgent(ctx, w.options, template, logger) }()
	}
	stop := func(w *worker) {
		t.Helper()
		if w.stop != nil {
			w.stop()
			if err := <-w.done; err != nil {
				t.Errorf("worker %s: %v", w.options.Name, err)
			}
			w.stop = nil
		}
	}
	wait := func(description string, check func() bool) {
		t.Helper()
		for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
			if check() {
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", description)
	}
	workers := make([]*worker, 0, 2)
	for _, name := range []string{"cloud-a", "cloud-b"} {
		root := t.TempDir()
		port, err := ports.projectPort(name)
		if err != nil {
			t.Fatal(err)
		}
		w := &worker{options: AgentOptions{
			StateDir: filepath.Join(root, "state"), Workspace: filepath.Join(root, "work"),
			InviteFile: filepath.Join(root, "invite.code"), Name: name, Syncthing: binary, SyncPort: port,
		}}
		if name == "cloud-a" {
			w.options.APIPort, err = freePort("127.0.0.1", 0)
			if err != nil {
				t.Fatal(err)
			}
		}
		start(w)
		t.Cleanup(func() { stop(w) })
		workers = append(workers, w)
	}
	for _, w := range workers {
		invite, err := host.CreateCode("127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(w.options.InviteFile, []byte(invite.Code+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		wait("device request", func() bool {
			if request := host.invite.pending(); request != nil && request.Name == w.options.Name {
				w.id = request.DeviceID
				return true
			}
			return false
		})
		if _, err := host.DecideGuest(w.id, true); err != nil {
			t.Fatal(err)
		}
		store := projects.Store{Directory: filepath.Join(w.options.StateDir, "projects"), FolderRoot: w.options.Workspace}
		var projectID string
		wait("approved worker's local copy", func() bool {
			entries, err := store.Projects()
			if err != nil || len(entries) != 1 {
				return false
			}
			projectID, w.folder = entries[0].ID, entries[0].Project.Folders[0].Path
			data, _ := os.ReadFile(filepath.Join(w.folder, "initial"))
			return string(data) == "initial"
		})
		if w.options.APIPort != 0 {
			token, err := agentapi.ReadToken(w.options.StateDir, agentapi.ManagementTokenFile)
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(t.Context(), "GET", "https://127.0.0.1:"+strconv.Itoa(w.options.APIPort)+"/api/v1/projects/"+projectID, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			config, err := agentapi.ClientTLS(w.options.StateDir)
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: &http.Transport{TLSClientConfig: config}}
			defer client.CloseIdleConnections()
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var info agentProjectState
			err = json.NewDecoder(resp.Body).Decode(&info)
			resp.Body.Close()
			if err != nil || resp.StatusCode != 200 || !info.Sync.Running || info.Sync.DeviceID != w.id ||
				info.Role != "guest" || len(info.Folders) != 1 || info.Folders[0].Path != w.folder {
				t.Fatalf("headless project details: %+v, %v", info, err)
			}
		}
		if err := RunAgent(t.Context(), w.options, template, logger); !errors.Is(err, unix.EWOULDBLOCK) {
			t.Fatalf("second process using the same identity: %v", err)
		}
		if err := os.Remove(w.options.InviteFile); err != nil {
			t.Fatal(err)
		}
	}
	if workers[0].id == workers[1].id {
		t.Fatal("two fresh state directories reused a device ID")
	}
	for _, w := range workers {
		stop(w)
	}
	for _, w := range workers {
		start(w)
	}
	wait("both original identities to reconnect without codes", func() bool {
		state, err := host.Status()
		connected := make(map[string]bool)
		for _, peer := range state.Sync.Peers {
			connected[peer.ID] = peer.Connected
		}
		return err == nil && len(connected) == 2 && connected[workers[0].id] && connected[workers[1].id]
	})
	if err := os.WriteFile(filepath.Join(workers[0].folder, "result"), []byte("from cloud-a"), 0600); err != nil {
		t.Fatal(err)
	}
	wait("worker edit to reach the other worker through the Manager", func() bool {
		data, _ := os.ReadFile(filepath.Join(workers[1].folder, "result"))
		return string(data) == "from cloud-a"
	})
}

func TestLinuxAgentFollowsNewManager(t *testing.T) {
	d := testDesktop(t)
	self, managerID, nextID := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, managerID)
	app, engine := openMember(t, d, entry, self, managerID)
	status := http.StatusForbidden
	engine.remembered, engine.index = 2, map[string]string{"old.txt": `{"deleted":true}`}
	files := []listedItem{{Name: "old.txt"}, {Name: "new.txt"}}
	manager := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/files" {
			_ = json.NewEncoder(w).Encode(map[string][]listedItem{entry.Project.Folders[0].ID: files})
			return
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(entry.Project.ForSharing())
	}))
	defer manager.Close()
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	file, options := filepath.Join(t.TempDir(), "invite.code"), &AgentOptions{}
	follow := func() error { return followInvitation(app, app.active, options, logger) }
	// Every start reads the invitation file once and then waits for an answer.
	start := func(code, wantManager, wantLog string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(code+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		output.Reset()
		options.InviteFile = file
		if err := errors.Join(follow(), pollAgentReconnect(t.Context(), d, app, logger)); err != nil || options.InviteFile != "" {
			t.Fatalf("the agent would use %q again: %v", options.InviteFile, err)
		}
		got := output.String()
		if app.active.HostID != wantManager || app.reconnect != nil || !strings.Contains(got, wantLog) {
			t.Fatalf("Manager %s, log %q; want %s and %q", app.active.HostID, got, wantManager, wantLog)
		}
	}
	expired := func(invitation string) string {
		t.Helper()
		code, err := parseCode(invitation)
		if err != nil {
			t.Fatal(err)
		}
		code.Expires = time.Now().Unix()
		return encodeInvitation(t, code)
	}
	current, next := testInvitation(t, manager, entry.Project.ID, managerID), testInvitation(t, manager, entry.Project.ID, nextID)
	start(expired(current), managerID, "the code of the current Manager expired") // The agent enrolled with this one.
	start(next, managerID, errAdmissionClosed.Error())
	// The first scan can keep the engine busy, also while a Manager that revoked
	// the access of this device ends its connection.
	options.InviteFile = file
	engine.refuse(managerID)
	for _, endpoint := range []string{"system/connections", "db/completion"} {
		engine.stall(endpoint)
		if err := follow(); !engineBusy(err) || options.InviteFile != file {
			t.Fatalf("gave up on the code while %s was slow: %v", endpoint, err)
		}
	}
	engine.stall("")
	engine.connect()
	status = http.StatusOK
	start(testInvitation(t, manager, strings.Repeat("e", 32), nextID), managerID, "another project")
	start(next, managerID, "would delete 1 items")
	if got := output.String(); !strings.Contains(got, "to approve device "+self) {
		t.Fatalf("nobody learns which device to approve: %q", got)
	}
	files = files[1:]
	// The Manager can have revoked the access of this device.
	app.managerMissing = time.Now().Add(-memberReturnDelay)
	start(current, managerID, "approved by Manager "+managerID)
	start(next, nextID, "approved by Manager "+nextID)
	start(expired(next), nextID, "the code of the current Manager expired")
	// The Manager answers with another certificate after it opened the project
	// again. Nobody approves the old code any more.
	engine.connect(nextID)
	code, err := parseCode(next)
	if err != nil {
		t.Fatal(err)
	}
	code.Fingerprint = strings.Repeat("0", 64)
	start(encodeInvitation(t, code), nextID, "already connected to Manager "+nextID)
}
