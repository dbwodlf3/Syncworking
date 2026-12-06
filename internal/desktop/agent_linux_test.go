package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
	if _, err := host.CreateProject("Cloud", []string{source}, binary); err != nil {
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
