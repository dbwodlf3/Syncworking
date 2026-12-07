package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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

func fixtureTransport(expected, served []byte, downloads *atomic.Int32) http.RoundTripper {
	const tag = "v1.2.3"
	return releaseTestTransport(func(r *http.Request) (*http.Response, error) {
		var body io.Reader
		switch r.URL.String() {
		case updateAPI:
			body = strings.NewReader(fixtureRelease(tag, expected))
		case updateDownloads + tag + "/" + patchName(tag):
			downloads.Add(1)
			body = bytes.NewReader(served)
		default:
			return nil, fmt.Errorf("unexpected request for %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, nil
	})
}

func TestPrepareVerifyAndDefer(t *testing.T) {
	const version = "v1.2.3"
	payload := []byte("verified application fixture")
	var downloads atomic.Int32
	client := &http.Client{Transport: fixtureTransport(payload, []byte(strings.Repeat("x", len(payload))), &downloads)}
	engine := updater.New(&testHost{})
	if err := engine.Init(updater.Config{CurrentVersion: "v1.0.1", Platform: "windows", Arch: "amd64",
		Providers: []updater.Provider{githubReleases{client: client}}, Window: updater.WindowNone}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	m := &Manager{engine: engine, ctx: ctx, cancel: cancel}
	t.Cleanup(m.Close)
	if _, err := m.Prepare(); err == nil || m.Info().ReadyVersion != "" {
		t.Fatal("accepted a digest mismatch")
	}
	client.Transport = fixtureTransport(payload, payload, &downloads)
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
	if downloads.Load() != 2 || m.Info().ReadyVersion != version {
		t.Fatal("deferred update downloaded again")
	}
	before := func() error { t.Fatal("restart must not touch projects"); return nil }
	if err := m.Restart("v1.0.2", before); err == nil {
		t.Fatal("accepted a different version")
	}
	path := engine.DownloadedPath()
	if err := os.WriteFile(path, []byte("modified since download"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Restart(version, before); err == nil || m.Info().ReadyVersion != "" {
		t.Fatal("accepted modified staging file")
	}
	if _, err := m.Prepare(); err != nil {
		t.Fatal(err)
	}
	path = engine.DownloadedPath()
	stop := errors.New("pending project")
	if err := m.Restart(version, func() error { return stop }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	m.Close()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ordinary quit left staged executable", err)
	}
}

func TestDeferredUpdateCache(t *testing.T) {
	payload := []byte("the official update")
	cache := filepath.Join(t.TempDir(), "Syncworking.pending-update")
	var downloads atomic.Int32
	client := &http.Client{Transport: fixtureTransport(payload, payload, &downloads)}
	prepareThenQuit := func() {
		engine := updater.New(&testHost{})
		source := githubReleases{client: client, cache: cache}
		if err := engine.Init(updater.Config{CurrentVersion: "v1.0.1", Platform: "windows", Arch: "amd64",
			Providers: []updater.Provider{source}, Window: updater.WindowNone}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		m := &Manager{engine: engine, ctx: ctx, cancel: cancel, cache: cache}
		defer m.Close()
		if version, err := m.Prepare(); err != nil || version != "v1.2.3" {
			t.Fatal(version, err)
		}
	}
	prepareThenQuit()
	prepareThenQuit()
	if downloads.Load() != 1 {
		t.Fatal("fetched deferred update twice")
	}
	if err := os.WriteFile(cache, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	prepareThenQuit()
	if downloads.Load() != 2 {
		t.Fatal("did not replace damaged cache")
	}
}

func TestMonitorRecoversFromOfflineReleaseCheck(t *testing.T) {
	payload := []byte("stable release fixture")
	var lookups, downloads atomic.Int32
	online := fixtureTransport(payload, payload, &downloads)
	client := &http.Client{Transport: releaseTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == updateAPI && lookups.Add(1) == 1 {
			return nil, errors.New("offline")
		}
		return online.RoundTrip(r)
	})}
	engine := updater.New(&testHost{})
	if err := engine.Init(updater.Config{CurrentVersion: "v1.0.6+preview", Platform: "windows", Arch: "amd64",
		Providers: []updater.Provider{githubReleases{client: client}}, Window: updater.WindowNone}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	m := &Manager{engine: engine, ctx: ctx, cancel: cancel}
	defer m.Close()
	var applied string
	m.monitor(func(version string) error { applied = version; return nil }, time.Hour, time.Millisecond, time.Millisecond)
	if applied != "v1.2.3" || lookups.Load() != 2 || downloads.Load() != 1 {
		t.Fatal("did not resume automatically after reconnecting", applied, lookups.Load(), downloads.Load())
	}
}
