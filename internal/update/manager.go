package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

type Info struct {
	Supported    bool
	Version      string
	ReadyVersion string
}

type Manager struct {
	mu         sync.Mutex
	engine     *updater.Updater
	ctx        context.Context
	cancel     context.CancelFunc
	ready      *updater.Release
	restarting bool
	cache      string
	wake       chan struct{}
}

// Unversioned development executables and command-line agents do not update.
func New(version string, engine *updater.Updater) (*Manager, error) {
	if _, valid := installedVersionParts(version); !valid || runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return nil, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cache := filepath.Join(filepath.Dir(exe), "Syncworking.pending-update")
	source := githubReleases{client: &http.Client{Timeout: 5 * time.Minute, CheckRedirect: releaseRedirect}, cache: cache}
	if err := engine.Init(updater.Config{
		CurrentVersion: version, Providers: []updater.Provider{source}, Window: updater.WindowNone,
	}); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{engine: engine, ctx: ctx, cancel: cancel, cache: cache, wake: make(chan struct{}, 1)}, nil
}

func (m *Manager) Info() Info {
	if m == nil {
		return Info{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info := Info{Supported: true, Version: m.engine.CurrentVersion()}
	if m.ready != nil {
		info.ReadyVersion = m.ready.Version
	}
	return info
}

// Prepare serializes background and manual checks. A staged update stays
// available after the user dismisses the notification.
func (m *Manager) Prepare() (string, error) {
	if m == nil {
		return "", errors.New("in-app updates require a released Windows x64 build")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return "", err
	}
	if m.ready != nil {
		return m.ready.Version, nil
	}
	rel, err := m.engine.Check(m.ctx)
	if err != nil || rel == nil {
		return "", err
	}
	if err := m.engine.DownloadAndInstall(m.ctx); err != nil {
		return "", err
	}
	m.ready = rel
	// A manual check can discover an update between scheduled checks.
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return rel.Version, nil
}

const (
	checkInterval = 6 * time.Hour
	retryInterval = 5 * time.Minute
	applyInterval = time.Minute
)

// ErrDeferred keeps the verified image staged while the PC is not eligible,
// the user has postponed the restart, or an admission is still in progress.
var ErrDeferred = errors.New("automatic update deferred")

// Monitor runs in the desktop process, including while the window is hidden.
// Both manual and automatic updates use the same release and restart checks.
func (m *Manager) Monitor(apply func(string) error) {
	m.monitor(apply, checkInterval, retryInterval, applyInterval)
}

func (m *Manager) monitor(apply func(string) error, checkEvery, retryAfter, applyAfter time.Duration) {
	if m == nil {
		return
	}
	var announced string
	var applyAt time.Time
	for m.ctx.Err() == nil {
		version, err := m.Prepare()
		delay := checkEvery
		switch {
		case err != nil:
			delay = retryAfter
		case version == "":
			announced = ""
		case announced != version:
			announced, applyAt = version, time.Now().Add(applyAfter)
			delay = applyAfter
		case time.Now().Before(applyAt):
			delay = time.Until(applyAt)
		default:
			err = apply(version)
			if err == nil {
				return // The helper owns the handoff.
			}
			delay = retryAfter
			if errors.Is(err, ErrDeferred) {
				delay = applyAfter
			}
		}
		select {
		case <-m.ctx.Done():
			return
		case <-m.wake:
		case <-time.After(delay):
		}
	}
}

func (m *Manager) Restart(version string, beforeRestart func() error) error {
	if m == nil {
		return errors.New("in-app updates are unavailable")
	}
	m.mu.Lock()
	if m.ctx.Err() != nil || m.restarting || m.ready == nil || version != m.ready.Version {
		m.mu.Unlock()
		return errors.New("the requested update is not ready")
	}
	// A user may leave the update staged for hours. Check the file again at
	// the point of handoff, before stopping any running projects.
	if err := verifyStaged(m.engine.DownloadedPath(), m.ready); err != nil {
		m.ready = nil
		m.mu.Unlock()
		return err
	}
	if err := beforeRestart(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.restarting = true
	if m.cache != "" {
		_ = os.Remove(m.cache)
	}
	m.mu.Unlock()
	// Restart calls the application's normal Quit hook, which calls Close.
	// Never hold the mutex while handing control to the helper.
	if err := m.engine.Restart(m.ctx); err != nil {
		m.mu.Lock()
		m.restarting = false
		m.mu.Unlock()
		return err
	}
	return nil
}

func verifyStaged(path string, rel *updater.Release) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return verifyImage(file, rel)
}

func verifyImage(file io.Reader, rel *updater.Release) error {
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, rel.Artifact.Size+1))
	if err != nil {
		return err
	}
	if n != rel.Artifact.Size || !bytes.Equal(hash.Sum(nil), rel.Verification.Digest) {
		return errors.New("the prepared update no longer matches the release")
	}
	return nil
}

func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	if path := m.engine.DownloadedPath(); !m.restarting && path != "" {
		// On an ordinary quit, keep at most one deferred download beside the
		// installed app. A future run revalidates it before reuse.
		if m.ready != nil && m.cache != "" {
			_ = os.Rename(path, m.cache)
		}
		_ = os.Remove(path)
		_ = os.Remove(filepath.Dir(path))
	}
}
