package update

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

// The test host has no window. Prepare and Restart use only Emit and Quit.
type testHost struct {
	updater.Host
	quit bool
}

func (*testHost) Emit(string, ...any) bool { return true }
func (h *testHost) Quit()                  { h.quit = true }

// releaseServer stands in for GitHub and offers at most one release.
type releaseServer struct {
	mu                 sync.Mutex
	tag                string // Empty while there is no release.
	image              []byte // What the release announces.
	served             []byte // What the download delivers, if not the image.
	offline            bool
	lookups, downloads atomic.Int32
}

func (s *releaseServer) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	answer := func(code int, body io.Reader) (*http.Response, error) {
		return &http.Response{StatusCode: code, Body: io.NopCloser(body)}, nil
	}
	switch url := r.URL.String(); {
	case url == updateAPI:
		s.lookups.Add(1)
		if s.offline {
			return nil, errors.New("offline")
		}
		if s.tag == "" {
			return answer(404, http.NoBody)
		}
		return answer(200, strings.NewReader(fixtureRelease(s.tag, s.image)))
	case url == updateDownloads+s.tag+"/"+patchName(s.tag):
		s.downloads.Add(1)
		if s.served != nil {
			return answer(200, bytes.NewReader(s.served))
		}
		return answer(200, bytes.NewReader(s.image))
	default:
		return nil, fmt.Errorf("unexpected request for %s", url)
	}
}

func testManager(t *testing.T, host updater.Host, server http.RoundTripper, cache string, changed func()) *Manager {
	t.Helper()
	m, err := newManager(updater.New(host), updater.Config{CurrentVersion: "v1.0.1", Platform: "windows", Arch: "amd64"},
		githubReleases{client: &http.Client{Transport: server}, cache: cache}, changed)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestPrepareVerifyAndDefer(t *testing.T) {
	const version = "v1.2.3"
	payload := []byte("verified application fixture")
	server := &releaseServer{tag: version, image: payload, served: bytes.Repeat([]byte("x"), len(payload))}
	m := testManager(t, &testHost{}, server, "", nil)
	if _, err := m.Prepare(); !errors.Is(err, errDownload) {
		t.Fatal("accepted a digest mismatch", err)
	}
	if info := m.Info(); info.State != Failed || info.Error != errDownload.Error() || info.Latest != version {
		t.Fatalf("state after a failed download: %+v", info)
	}
	server.served = nil
	results := make(chan error, 2)
	for range 2 {
		go func() {
			got, err := m.Prepare()
			if err == nil && got != version {
				err = fmt.Errorf("unexpected prepared version %q", got)
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	want := Info{Supported: true, Latest: version, State: Ready, Percent: 100, Notes: updateNotes + version}
	if server.downloads.Load() != 2 || m.Info() != want {
		t.Fatalf("deferred update downloaded %d times: %+v", server.downloads.Load(), m.Info())
	}
	if err := m.Restart("v1.0.2", func() error { t.Error("touched projects for another version"); return nil }); err == nil {
		t.Fatal("accepted a different version")
	}
	if err := os.WriteFile(m.engine.DownloadedPath(), []byte("modified since download"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Restart(version, func() error { return nil }); !errors.Is(err, errChanged) || m.Info().State != Failed {
		t.Fatal("accepted modified staging file", err)
	}
	if _, err := m.Prepare(); err != nil {
		t.Fatal(err)
	}
	path := m.engine.DownloadedPath()
	stop := errors.New("pending project")
	if err := m.Restart(version, func() error { return stop }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	m.Close()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ordinary quit left staged executable", err)
	}
}

func TestInfoDuringDownload(t *testing.T) {
	online := &releaseServer{tag: "v1.2.3", image: []byte("a large application image")}
	finish, progress := make(chan struct{}), make(chan Info, 1)
	host := &readyHost{}
	var changes atomic.Int32
	var m *Manager
	m = testManager(t, host, releaseTestTransport(func(r *http.Request) (*http.Response, error) {
		response, err := online.RoundTrip(r)
		if err == nil && r.URL.String() != updateAPI {
			data := online.image
			reader, writer := io.Pipe()
			response.Body = reader
			go func() {
				writer.Write(data[:len(data)/2])
				<-finish
				writer.Write(data[len(data)/2:])
				writer.Close()
			}()
		}
		return response, err
	}), "", func() {
		changes.Add(1)
		if got := m.Info(); got.Percent > 0 {
			select {
			case progress <- got:
			default:
			}
		}
	})
	host.info = m.Info
	prepared := make(chan error, 1)
	go func() { _, err := m.Prepare(); prepared <- err }()
	select {
	case got := <-progress:
		if got.State != Downloading || got.Latest != "v1.2.3" || got.Percent != 48 {
			t.Errorf("state during the download: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("the page could not read the progress of the download")
	}
	seen := changes.Load()
	close(finish)
	if err := <-prepared; err != nil {
		t.Fatal(err)
	}
	if host.announced != Ready || changes.Load() == seen {
		t.Fatalf("the page was told about an update it could not see: %q", host.announced)
	}
}

// readyHost reads the state as the page does when an update is announced.
type readyHost struct {
	testHost
	info      func() Info
	announced string
}

func (h *readyHost) Emit(name string, _ ...any) bool {
	if name == updater.EventUpdateReady {
		h.announced = h.info().State
	}
	return true
}

func TestDeferredUpdateCache(t *testing.T) {
	server := &releaseServer{tag: "v1.2.3", image: []byte("the official update")}
	cache := filepath.Join(t.TempDir(), "Syncworking.pending-update")
	prepareThenQuit := func() {
		m := testManager(t, &testHost{}, server, cache, nil)
		defer m.Close()
		if version, err := m.Prepare(); err != nil || version != "v1.2.3" {
			t.Fatal(version, err)
		}
	}
	prepareThenQuit()
	prepareThenQuit()
	if server.downloads.Load() != 1 {
		t.Fatal("fetched deferred update twice")
	}
	if err := os.WriteFile(cache, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	prepareThenQuit()
	if server.downloads.Load() != 2 {
		t.Fatal("did not replace damaged cache")
	}
	server.tag = ""
	if version, err := testManager(t, &testHost{}, server, cache, nil).Prepare(); err != nil || version != "" {
		t.Fatal(version, err)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("kept the download of a withdrawn release", err)
	}
}

func TestPreparedUpdateFollowsTheLatestRelease(t *testing.T) {
	server := &releaseServer{tag: "v1.2.3", image: []byte("faulty build")}
	var m *Manager
	m = testManager(t, &testHost{}, server, "", func() {
		if info := m.Info(); info.State == Ready && info.Percent != 100 {
			t.Errorf("a previous download made a new release look ready: %+v", info)
		}
	})
	prepare := func(want string, downloads int32) {
		t.Helper()
		if version, err := m.Prepare(); err != nil || version != want || server.downloads.Load() != downloads {
			t.Fatalf("prepared %q after %d downloads: %v", version, server.downloads.Load(), err)
		}
	}
	prepare("v1.2.3", 1)
	server.offline = true
	prepare("v1.2.3", 1)
	server.offline = false
	server.image = []byte("repaired build")
	prepare("v1.2.3", 2)
	server.tag = "v1.2.4"
	prepare("v1.2.4", 3)
	server.tag = ""
	prepare("", 3)
	if info := m.Info(); info != (Info{Supported: true, State: Idle}) {
		t.Fatalf("still offers a withdrawn release: %+v", info)
	}
	if err := m.Restart("v1.2.4", func() error { return nil }); !errors.Is(err, ErrNotReady) {
		t.Fatal("installed a withdrawn release", err)
	}
}

func TestCheckLeavesRestartingUpdateAlone(t *testing.T) {
	server := &releaseServer{tag: "v1.2.3", image: []byte("first build")}
	m := testManager(t, &testHost{}, server, "", nil)
	if _, err := m.Prepare(); err != nil {
		t.Fatal(err)
	}
	path := m.engine.DownloadedPath()
	if err := m.prepareRestart(server.tag, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	defer func() { m.restarting = false }() // No helper owns the file in this test.
	server.tag = "v1.2.4"
	if _, err := m.Prepare(); !errors.Is(err, ErrNotReady) || m.engine.DownloadedPath() != path || server.lookups.Load() != 1 {
		t.Fatal("replaced an update during restart", err)
	}
}

func TestReclaimAfterFailedInstallation(t *testing.T) {
	directory := t.TempDir()
	exe, cache := filepath.Join(directory, "Syncworking.exe"), filepath.Join(directory, "Syncworking.pending-update")
	for _, name := range []string{
		"Syncworking.exe", "Syncworking.exe.bak", "Syncworking.exe.old.17", "Syncworking.exe.config",
		"wails-update-1/Syncworking-v1.2.3-windows-amd64.exe", "wails-update-2/.artifact", "wails-update-3/Other.exe", "syncthing/syncthing.exe",
	} {
		path := filepath.Join(directory, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0700), os.WriteFile(path, []byte(name), 0600)); err != nil {
			t.Fatal(err)
		}
	}
	reclaim(exe, cache)
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	if want := []string{"Syncworking.exe", "Syncworking.exe.config", "Syncworking.pending-update", "syncthing", "wails-update-3"}; !slices.Equal(left, want) {
		t.Fatalf("left %v, want %v", left, want)
	}
	if data, err := os.ReadFile(cache); err != nil || !strings.HasSuffix(string(data), "v1.2.3-windows-amd64.exe") {
		t.Fatalf("lost the verified download: %q, %v", data, err)
	}
}

func TestReclaimKeepsUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	keep := []string{
		"Syncworking.exe.old.notes", "wails-update-22/Syncworking-notes.txt",
		"wails-update-notes/.artifact", "wails-update-22/Syncworking-v1.0.0-backup.exe",
	}
	for _, name := range keep {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reclaim(filepath.Join(dir, "Syncworking.exe"), filepath.Join(dir, "Syncworking.pending-update"))
	for _, name := range keep {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != name {
			t.Errorf("changed unrelated file %q: %v", name, err)
		}
	}
}

// monitorTest runs Monitor on a fake clock. The plan can change while it waits.
type monitorTest struct {
	*Manager
	stateMu   sync.Mutex
	automatic bool
	waiting   string
	planned   string // The version that was last asked about.
	refuse    error
	restarts  []time.Time
}

func startMonitor(t *testing.T, server *releaseServer) *monitorTest {
	m := &monitorTest{Manager: testManager(t, &testHost{}, server, "", nil), automatic: true}
	go m.Monitor(func(version string) (bool, string) {
		m.stateMu.Lock()
		defer m.stateMu.Unlock()
		m.planned = version
		return m.automatic, m.waiting
	}, func(string) error {
		m.stateMu.Lock()
		defer m.stateMu.Unlock()
		m.restarts = append(m.restarts, time.Now())
		return m.refuse
	})
	synctest.Wait()
	return m
}

func (m *monitorTest) setPlan(automatic bool, waiting string, refuse error) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.automatic, m.waiting, m.refuse = automatic, waiting, refuse
}

type monitorSnapshot struct {
	Info
	planned  string
	restarts []time.Time
}

func (m *monitorTest) after(d time.Duration) monitorSnapshot {
	time.Sleep(d)
	synctest.Wait()
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return monitorSnapshot{m.Info(), m.planned, slices.Clone(m.restarts)}
}

func TestMonitorAnnouncesEachRestartInFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := startMonitor(t, &releaseServer{tag: "v1.2.3", image: []byte("update")})
		announced := func(info Info) bool {
			return info.State == Ready && info.Waiting == "" && info.RestartAt == time.Now().Add(graceInterval).Unix()
		}
		if info := m.Info(); !announced(info) {
			t.Fatalf("first announcement: %+v", info)
		}
		// Postponing during the notice withdraws it at once.
		m.after(graceInterval / 2)
		m.setPlan(false, "", nil)
		m.Reconsider()
		if info := m.Info(); info.RestartAt != 0 {
			t.Fatalf("postponed restart still announced: %+v", info)
		}
		if info := m.after(6 * time.Hour); info.RestartAt != 0 || len(info.restarts) != 0 {
			t.Fatalf("restarted while postponed: %+v", info)
		}
		m.setPlan(true, "", nil)
		if info := m.after(graceInterval); !announced(info.Info) || len(info.restarts) != 0 {
			t.Fatalf("restart after a postponement was not announced: %+v", info)
		}
		// Something that starts during the notice holds the restart back.
		m.setPlan(true, "work", nil)
		if info := m.after(graceInterval); info.RestartAt != 0 || info.Waiting != "work" || len(info.restarts) != 0 {
			t.Fatalf("restarted during work: %+v", info)
		}
		m.setPlan(true, "", nil)
		if info := m.after(graceInterval); !announced(info.Info) {
			t.Fatalf("no new announcement: %+v", info)
		}
		// A PC that slept through the notice gives another one.
		m.set(func() { m.info.RestartAt -= int64(time.Hour / time.Second) })
		if info := m.after(graceInterval); !announced(info.Info) || len(info.restarts) != 0 {
			t.Fatalf("no new announcement after sleeping: %+v", info)
		}
		at := m.Info().RestartAt
		restarts := m.after(graceInterval).restarts
		if len(restarts) != 1 || restarts[0].Unix() != at {
			t.Fatalf("restarted at %v, announced for %d", restarts, at)
		}
	})
}

func TestMonitorAnnouncesAgainAfterAFailedRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := startMonitor(t, &releaseServer{tag: "v1.2.3", image: []byte("update")})
		m.setPlan(true, "", errHelper)
		if info := m.after(graceInterval); info.RestartAt != 0 || len(info.restarts) != 1 || info.planned != "" {
			t.Fatalf("after a failed restart: %+v", info)
		}
		if info := m.after(retryInterval); info.RestartAt != time.Now().Add(graceInterval).Unix() || len(info.restarts) != 1 {
			t.Fatalf("retried without notice: %+v", info)
		}
	})
}

func TestMonitorChecksForWithdrawnReleaseBeforeRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &releaseServer{tag: "v1.2.3", image: []byte("update")}
		m := startMonitor(t, server)
		m.setPlan(true, "viewer", nil)
		m.after(time.Hour)
		server.mu.Lock()
		server.tag = ""
		server.mu.Unlock()
		m.setPlan(true, "", nil)
		if info := m.after(2 * graceInterval); info.State != Idle || info.RestartAt != 0 || len(info.restarts) != 0 || info.planned != "" {
			t.Fatalf("still installs the withdrawn release: %+v", info)
		}
	})
}

func TestMonitorRetriesLessAndLess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &releaseServer{tag: "v1.2.3", image: []byte("update"), offline: true}
		m := startMonitor(t, server)
		for attempts, wait := int32(1), retryInterval; attempts < 9; attempts++ {
			if info := m.Info(); info.State != Failed || info.Error != errLookup.Error() || server.lookups.Load() != attempts {
				t.Fatalf("after %d of %d lookups: %+v", server.lookups.Load(), attempts, info)
			}
			m.after(wait - time.Second)
			if server.lookups.Load() != attempts {
				t.Fatalf("lookup %d came early", attempts+1)
			}
			m.after(time.Second)
			wait = min(2*wait, checkInterval)
		}
		server.mu.Lock()
		server.offline = false
		server.mu.Unlock()
		if info := m.after(checkInterval); info.State != Ready || server.downloads.Load() != 1 {
			t.Fatalf("did not resume after reconnecting: %+v", info)
		}
	})
}
