package desktop

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestAdmissionRetriesBeforeConfigurationAndStopsOnSaveFailure(t *testing.T) {
	store := projects.Store{Directory: t.TempDir(), FolderRoot: t.TempDir()}
	project, err := projects.New("Studio", []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	manager := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(project.ForSharing())
	}))
	defer manager.Close()
	addr := manager.Listener.Addr().(*net.TCPAddr)
	code := connectionCode{
		Host: addr.IP.String(), InvitePort: addr.Port, SyncPort: 22001,
		DeviceID: strings.TrimSuffix(strings.Repeat("AAAAAAA-", 8), "-"), ProjectID: project.ID,
		Fingerprint: fmt.Sprintf("%x", sha256.Sum256(manager.Certificate().Raw)), Expires: time.Now().Add(time.Minute).Unix(),
	}
	local := strings.TrimSuffix(strings.Repeat("BBBBBBB-", 8), "-")
	devices := []map[string]string{{"deviceID": local}}
	done := make(chan struct{})
	var configured atomic.Value
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /rest/config/folders":
			fmt.Fprint(w, "[]")
		case "GET /rest/config/defaults/folder":
			fmt.Fprint(w, "{}")
		case "GET /rest/config/devices":
			_ = json.NewEncoder(w).Encode(devices)
		case "PUT /rest/config/folders":
			var folders json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&folders); err != nil {
				t.Error(err)
			}
			configured.Store(folders)
		case "GET /rest/config":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"devices": devices, "folders": configured.Load(), "defaults": map[string]any{"device": struct{}{}},
			})
		case "PUT /rest/config":
			// The engine has accepted the pairing, but the target space
			// is unavailable by the time we persist the new registration.
			if err := os.WriteFile(filepath.Join(store.Directory, "spaces.json"), []byte("[]"), 0600); err != nil {
				t.Error(err)
			}
		case "POST /rest/system/shutdown":
			close(done)
		default:
			t.Errorf("unexpected engine request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer engine.Close()
	profile := t.TempDir()
	session := &syncSession{
		url: engine.URL, client: engine.Client(), deviceID: local, projectID: project.ID,
		manifestDir: filepath.Join(profile, "manifest"), role: "guest", done: done,
	}
	app := &App{
		store: store, engine: &syncEngine{root: filepath.Join(profile, "profiles"), active: session, ignoreTemplate: testIgnoreTemplate(t)},
		waiting: &pendingJoin{code: code, spaceID: projects.DefaultSpaceID, deviceID: local},
	}
	if _, err := app.CheckJoin(); err == nil || app.waiting == nil || app.engine.active == nil {
		t.Fatalf("transient admission failure prevented retry: %v", err)
	}
	if _, err := app.CheckJoin(); !errors.Is(err, projects.ErrSpaceMissing) {
		t.Fatalf("expected catalog failure, got %v", err)
	}
	if !session.exited() || app.engine.active != nil || app.waiting != nil || app.active != nil {
		t.Fatal("a failed registration left an unregistered sync session running")
	}
	if _, err := store.Read(guestEntryID(code)); !os.IsNotExist(err) {
		t.Fatal("unexpected guest registration", err)
	}
}
