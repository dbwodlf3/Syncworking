package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

// Info is what the window shows. Reading it never waits for a check or a download.
type Info struct {
	Supported bool
	Latest    string // The newer release, if one was found.
	State     string
	Percent   int    // How much of Latest has arrived.
	RestartAt int64  // When this PC restarts by itself, in Unix seconds, or 0.
	Waiting   string // What an automatic restart waits for.
	Error     string // Why the last check or download failed and what to do.
	Notes     string // The page that describes Latest.
}

const (
	Idle        = "idle"
	Checking    = "checking"
	Downloading = "downloading"
	Ready       = "ready"
	Failed      = "failed"
)

type Manager struct {
	// work serializes checks, downloads and restarts. A download can hold it
	// for minutes, so reading the state must not wait for it.
	work       sync.Mutex
	engine     *updater.Updater
	ctx        context.Context
	cancel     context.CancelFunc
	restarting bool      // Guarded by work.
	checked    time.Time // When GitHub last answered. Guarded by work.
	cache      string
	wake       chan struct{}
	changed    func() // Tells the window to read Info again.

	mu      sync.Mutex
	release *updater.Release // The release being downloaded or already staged.
	info    Info             // Without the fields that follow from release.
}

// New returns nil for unversioned development executables and command-line
// agents, which do not update.
func New(version string, engine *updater.Updater, changed func()) (*Manager, error) {
	if _, valid := installedVersionParts(version); !valid || runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return nil, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cache := filepath.Join(filepath.Dir(exe), "Syncworking.pending-update")
	reclaim(exe, cache)
	source := githubReleases{client: &http.Client{CheckRedirect: releaseRedirect}, cache: cache}
	return newManager(engine, updater.Config{CurrentVersion: version}, source, changed)
}

func newManager(engine *updater.Updater, config updater.Config, source githubReleases, changed func()) (*Manager, error) {
	m := &Manager{engine: engine, cache: source.cache, wake: make(chan struct{}, 1), changed: changed, info: Info{State: Idle}}
	source.arrived = func(percent int) { m.set(func() { m.info.Percent = percent }) }
	config.Providers, config.Window = []updater.Provider{source}, updater.WindowNone
	if err := engine.Init(config); err != nil {
		return nil, err
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	return m, nil
}

// reclaim cleans up beside the executable after an update that was interrupted
// or not installed. It keeps a finished download, which is verified before use.
func reclaim(exe, cache string) {
	directory, name := filepath.Split(exe)
	entries, _ := os.ReadDir(directory)
	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		switch {
		case entry.IsDir() && numbered(entry.Name(), "wails-update-"):
			files, _ := os.ReadDir(path)
			for _, file := range files {
				if !file.Type().IsRegular() {
					continue
				}
				target := filepath.Join(path, file.Name())
				if file.Name() == ".artifact" {
					_ = os.Remove(target)
					continue
				}
				tag := strings.TrimSuffix(strings.TrimPrefix(file.Name(), "Syncworking-"), "-windows-amd64.exe")
				if _, valid := releaseVersionParts(tag); valid && file.Name() == patchName(tag) {
					_ = os.Rename(target, cache)
				}
			}
			_ = os.Remove(path)
		case entry.Type().IsRegular() && (entry.Name() == name+".bak" || numbered(entry.Name(), name+".old.")):
			_ = os.Remove(path)
		}
	}
}

func numbered(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	_, err := strconv.ParseUint(suffix, 10, 64)
	return err == nil
}

func (m *Manager) Info() Info {
	if m == nil {
		return Info{State: Idle}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current()
}

// Call with mu held.
func (m *Manager) current() Info {
	info := m.info
	info.Supported = true
	if m.release != nil {
		info.Latest, info.Notes = m.release.Version, updateNotes+m.release.Version
		// A check leaves the staged release available offline. Once we start
		// replacing it, the previous path says nothing about the new download.
		if m.engine.State() == updater.StateReady || info.State == Checking && m.engine.DownloadedPath() != "" {
			info.State, info.Error = Ready, ""
		}
	}
	return info
}

func (m *Manager) set(change func()) {
	m.mu.Lock()
	before := m.current()
	change()
	visible := m.current() != before
	m.mu.Unlock()
	if visible {
		m.notify()
	}
}

func (m *Manager) notify() {
	if m.changed != nil {
		m.changed()
	}
}

func (m *Manager) announce(restartAt int64, waiting string) {
	m.set(func() { m.info.RestartAt, m.info.Waiting = restartAt, waiting })
}

// fail logs the cause and returns the advice, which the window also shows.
func (m *Manager) fail(advice, cause error) error {
	if err := m.ctx.Err(); err != nil {
		return err // The app is closing.
	}
	log.Printf("app update: %v", cause)
	m.set(func() { m.info = Info{State: Failed, Error: advice.Error()} })
	return advice
}

// staged returns the release waiting for a restart. Call with work held.
func (m *Manager) staged() *updater.Release {
	if m.engine.DownloadedPath() == "" {
		return nil
	}
	return m.release
}

// Prepare looks for a newer release now, downloads it and returns its version,
// or "" if this build is the latest.
func (m *Manager) Prepare() (string, error) {
	if m == nil {
		return "", errUnsupported
	}
	version, err := m.prepare(0)
	if version != "" {
		m.rouse()
	}
	return version, err
}

// prepare uses GitHub's last answer unless it is older than maxAge.
func (m *Manager) prepare(maxAge time.Duration) (string, error) {
	m.work.Lock()
	defer m.work.Unlock()
	if err := m.ctx.Err(); err != nil {
		return "", err
	}
	if m.restarting {
		return "", ErrNotReady
	}
	staged := m.staged()
	if staged != nil && time.Since(m.checked) < maxAge {
		return staged.Version, nil
	}
	m.set(func() { m.info.State, m.info.Error = Checking, "" })
	latest, err := m.engine.Check(m.ctx)
	if err != nil && staged == nil {
		return "", m.fail(errLookup, err)
	}
	if err != nil {
		log.Printf("app update: %v", err)
		return staged.Version, nil // It can be installed without a connection.
	}
	m.checked = time.Now()
	if latest == nil {
		// A downloaded release may have been withdrawn.
		m.set(func() { m.release, m.info = nil, Info{State: Idle} })
		_ = os.Remove(m.cache)
		return "", nil
	}
	if staged != nil && staged.Version == latest.Version && bytes.Equal(staged.Verification.Digest, latest.Verification.Digest) {
		return staged.Version, nil
	}
	m.set(func() { m.release, m.info = latest, Info{State: Downloading} })
	if err := m.engine.DownloadAndInstall(m.ctx); err != nil {
		var file *fs.PathError
		if errors.As(err, &file) {
			return "", m.fail(errStorage, err)
		}
		return "", m.fail(errDownload, err)
	}
	m.notify()
	return latest.Version, nil
}

const (
	checkInterval = 6 * time.Hour
	retryInterval = 5 * time.Minute
	graceInterval = time.Minute // Between announcing a restart and restarting.
)

// These reach the update controls, where the page translates them.
var (
	ErrNotReady    = errors.New("요청한 업데이트가 아직 준비되지 않았습니다. 업데이트를 다시 확인하세요")
	errUnsupported = errors.New("앱 업데이트는 배포된 Windows x64 버전에서 사용할 수 있습니다")
	errChanged     = errors.New("받아 둔 업데이트가 배포본과 달라 사용할 수 없습니다. 업데이트를 다시 확인하세요")
	errLookup      = errors.New("새 버전을 확인하지 못했습니다. 인터넷 연결을 확인하거나 잠시 뒤 다시 시도하세요")
	errDownload    = errors.New("업데이트를 내려받지 못했습니다. 인터넷 연결을 확인하거나 잠시 뒤 다시 시도하세요")
	errStorage     = errors.New("업데이트를 저장하지 못했습니다. 디스크 공간과 앱 설치 폴더의 쓰기 권한을 확인하세요")
	errHelper      = errors.New("업데이트를 설치하는 프로그램을 시작하지 못했습니다. 잠시 뒤 다시 시도하거나 새 설치 파일로 업데이트하세요")
)

// ErrDeferred keeps the verified image staged while the PC is not eligible,
// the user has postponed the restart, or it would interrupt something.
var ErrDeferred = errors.New("automatic update deferred")

// Plan says whether this PC restarts into a version by itself and what has to
// end first. The version is empty while there is nothing to install.
type Plan func(version string) (automatic bool, waiting string)

// Monitor runs in the desktop process, including while the window is hidden.
// Both manual and automatic updates use the same release and restart checks.
func (m *Manager) Monitor(plan Plan, restart func(version string) error) {
	if m == nil {
		return
	}
	retry := retryInterval
	for m.ctx.Err() == nil {
		next, err := m.advance(plan, restart)
		if err != nil {
			plan("")
			// Each attempt can cost a full download.
			next, retry = retry, min(2*retry, checkInterval)
		} else {
			retry = retryInterval
		}
		select {
		case <-m.ctx.Done():
		case <-m.wake:
		case <-time.After(next):
		}
	}
}

// advance takes the next step towards a restart and returns when to look again.
func (m *Manager) advance(plan Plan, restart func(string) error) (time.Duration, error) {
	version, err := m.prepare(checkInterval)
	if err != nil {
		return 0, err
	}
	automatic, waiting := plan(version)
	late := time.Since(time.Unix(m.Info().RestartAt, 0))
	switch {
	case version == "":
		return checkInterval, nil
	case !automatic || waiting != "":
		m.announce(0, waiting)
		return graceInterval, nil
	case late < 0:
		return -late, nil
	case late > graceInterval:
		// Nothing is announced yet, or this PC slept through the notice. The
		// release may have been withdrawn since its download.
		if latest, err := m.prepare(graceInterval); err != nil || latest != version {
			return 0, err
		}
		m.announce(time.Now().Add(graceInterval).Unix(), "")
		return graceInterval, nil
	}
	if err := restart(version); err != nil {
		m.announce(0, "") // The next attempt gets its own notice.
		if errors.Is(err, ErrDeferred) {
			return 0, nil
		}
		return 0, err
	}
	return checkInterval, nil // The helper owns the handoff.
}

// Reconsider withdraws an announced restart and has Monitor ask for a new plan.
func (m *Manager) Reconsider() {
	if m != nil {
		m.announce(0, "")
		m.rouse()
	}
}

func (m *Manager) rouse() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) Restart(version string, beforeRestart func() error) error {
	if m == nil {
		return errUnsupported
	}
	if err := m.prepareRestart(version, beforeRestart); err != nil {
		return err
	}
	// Restart calls the application's normal Quit hook, which calls Close.
	// Never hold the mutex while handing control to the helper.
	if err := m.engine.Restart(m.ctx); err != nil {
		m.work.Lock()
		m.restarting = false
		m.work.Unlock()
		log.Printf("app update: %v", err)
		return errHelper
	}
	return nil
}

func (m *Manager) prepareRestart(version string, beforeRestart func() error) error {
	m.work.Lock()
	defer m.work.Unlock()
	rel := m.staged()
	if m.ctx.Err() != nil || m.restarting || rel == nil || version != rel.Version {
		return ErrNotReady
	}
	if err := beforeRestart(); err != nil {
		return err
	}
	// A user may leave the update staged for hours. Check the file again at
	// the point of handoff.
	if err := verifyStaged(m.engine.DownloadedPath(), rel); err != nil {
		m.checked = time.Time{}
		m.set(func() { m.release = nil })
		return m.fail(errChanged, err)
	}
	m.restarting = true
	_ = os.Remove(m.cache)
	return nil
}

func verifyStaged(path string, rel *updater.Release) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, rel.Artifact.Size+1))
	if err != nil {
		return err
	}
	if n != rel.Artifact.Size || !bytes.Equal(hash.Sum(nil), rel.Verification.Digest) {
		return errChanged
	}
	return nil
}

func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.cancel()
	m.work.Lock()
	defer m.work.Unlock()
	if path := m.engine.DownloadedPath(); !m.restarting && path != "" {
		// On an ordinary quit, keep at most one deferred download beside the
		// installed app. A future run revalidates it before reuse.
		if m.staged() != nil && m.cache != "" {
			_ = os.Rename(path, m.cache)
		}
		_ = os.Remove(path)
		_ = os.Remove(filepath.Dir(path))
	}
}
