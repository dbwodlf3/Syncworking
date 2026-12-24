//go:build !headless

package desktop

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/update"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
)

func TestNativeStartupRestoresBeforeWindowOpens(t *testing.T) {
	d := &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json"), releaseVersion: "v1.2.3"}
	if err := atomicfile.WriteJSON(d.updateProjectsPath(), updateProjects{Version: d.releaseVersion}); err != nil {
		t.Fatal(err)
	}
	window := &WindowService{Desktop: d, startup: make(chan startupProjectsResult, 1)}
	if err := window.ServiceStartup(t.Context(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(d.updateProjectsPath()); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup waited for the webview to request project restoration")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := window.RestoreStartupProjects(); err != nil {
		t.Fatal(err)
	}
}

type updateHost struct{ updater.Host }

func (updateHost) Emit(string, ...any) bool { return true }

// publishedRelease answers like GitHub with one release, or none.
type publishedRelease struct{ tag string }

func (p *publishedRelease) RoundTrip(r *http.Request) (*http.Response, error) {
	image := []byte("a new build")
	body, code := image, http.StatusOK
	if r.URL.Host == "api.github.com" {
		name := "Syncworking-" + p.tag + "-windows-amd64.exe"
		body = fmt.Appendf(nil, `{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":"https://github.com/dbwodlf3/Syncworking/releases/download/%s/%s","state":"uploaded","size":%d,"digest":"sha256:%x"}]}`,
			p.tag, name, p.tag, name, len(image), sha256.Sum256(image))
		if p.tag == "" {
			code = http.StatusNotFound
		}
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func TestPreparedUpdateInTheWindow(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		t.Skip("in-app updates are for Windows x64")
	}
	const latest = "v1.2.3"
	github := &publishedRelease{latest}
	transport := http.DefaultTransport
	http.DefaultTransport = github
	defer func() { http.DefaultTransport = transport }()
	engine := updater.New(updateHost{})
	updates, err := update.New("v1.0.1", engine, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer updates.Close()
	d := &WindowService{updates: updates, Desktop: &Desktop{library: t.TempDir(), releaseVersion: "v1.0.1", lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}}
	prepared := func() DesktopUpdateInfo {
		t.Helper()
		version, err := d.CheckUpdate()
		info := d.UpdateInfo()
		if err != nil || version != latest || info.State != update.Ready || info.Latest != latest || info.Version != "v1.0.1" || info.Notes == "" {
			t.Fatalf("prepared %q: %+v, %v", version, info, err)
		}
		return info
	}
	if info := prepared(); info.Postponed || info.Error != "" {
		t.Fatalf("fresh update: %+v", info)
	}
	// Running work is named first and stays untouched.
	d.receiving.enter(programLane)
	var coded codedError
	if err := d.ApplyUpdate(latest); !errors.As(err, &coded) || coded.code != "work-running" || err.Error() != interruptionTexts["work"] {
		t.Fatal("restart during a program", err)
	}
	if !d.receiving.enter(appLane) || d.UpdateInfo().Error != "" {
		t.Fatal("a refused restart changed something")
	}
	if err := d.DeferUpdate("v1.2.4"); !errors.Is(err, update.ErrNotReady) || d.UpdateInfo().Postponed {
		t.Fatal("postponed an unknown update", err)
	}
	if err := d.DeferUpdate(latest); err != nil || !d.UpdateInfo().Postponed {
		t.Fatal("not postponed", err)
	}
	// A restart that cannot begin counts as an attempt and leaves no handoff.
	for attempt := range len(updateRetryDelays) + 1 {
		if err := os.WriteFile(engine.DownloadedPath(), []byte("removed by security software"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := d.ApplyUpdateAnyway(latest); err == nil || d.UpdateInfo().State != update.Failed || d.UpdateInfo().Error != err.Error() {
			t.Fatalf("installed a changed file: %v, %+v", err, d.UpdateInfo())
		}
		if _, err := os.Stat(d.updateProjectsPath()); !os.IsNotExist(err) || !d.receiving.enter(modelLane) {
			t.Fatal("a failed restart left its handoff or a closed receiver behind", err)
		}
		want := errUpdateMissed.Error()
		if attempt == len(updateRetryDelays) {
			want = errUpdateGivenUp.Error()
		}
		if info := prepared(); info.Error != want {
			t.Fatalf("after attempt %d: %+v", attempt+1, info)
		}
	}
	github.tag = ""
	if version, err := d.CheckUpdate(); err != nil || version != "" || d.UpdateInfo() != (DesktopUpdateInfo{Info: update.Info{Supported: true, State: update.Idle}, Version: "v1.0.1"}) {
		t.Fatalf("withdrawn release: %q, %+v, %v", version, d.UpdateInfo(), err)
	}
}

func TestDevelopmentBuildHasNoUpdates(t *testing.T) {
	d := &WindowService{Desktop: &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json")}}
	if info := d.UpdateInfo(); info != (DesktopUpdateInfo{Info: update.Info{State: update.Idle}}) {
		t.Fatalf("%+v", info)
	}
	if err := d.ApplyUpdate("v1.2.3"); err == nil || !d.receiving.enter(programLane) {
		t.Fatal("an unavailable update must leave the receiver alone", err)
	}
}

func TestHiddenWindowStaysHiddenOnce(t *testing.T) {
	t.Setenv(hiddenStart, "")
	for _, hidden := range []bool{true, false} {
		startHidden(hidden)
		if startsHidden() != hidden || startsHidden() {
			t.Fatal("wrong start after a restart with a hidden window:", hidden)
		}
	}
}

func TestAutomaticUpdateWaitsForAPerson(t *testing.T) {
	d := &WindowService{Desktop: &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json"), sessions: map[string]*App{}}}
	entry := registerAgentProject(t, d.Desktop, "Local fixture")
	entry.Role = "guest"
	if err := d.registry().Save(entry); err != nil {
		t.Fatal(err)
	}
	plan := func(want string, closed bool) {
		t.Helper()
		if automatic, waiting := d.Desktop.planUpdate("v1.2.3"); !automatic || waiting != want || d.receiving.isClosed() != closed {
			t.Fatalf("waits for %q with the receiver closed: %t", waiting, d.receiving.isClosed())
		}
	}
	d.SetUnsavedInput(true)
	plan("input", false)
	d.receiving.enter(programLane)
	plan("input", false) // Others would wait for the person, not for the program.
	if got := d.interruptions().describe(); got != interruptionTexts["input"]+"\n"+interruptionTexts["work"] {
		t.Fatalf("a person who restarts is told: %q", got)
	}
	d.SetUnsavedInput(false)
	plan("work", true)
	// An approved request can wait for an answer about deleted files.
	request := &pendingReconnect{}
	d.sessions[entry.ID] = &App{reconnect: request}
	plan("work", true)
	request.approved = true
	plan("reconnect", false)
	d.receiving.leave(programLane)
	plan("reconnect", false)
	request.approved = false
	plan("admission", true)
	delete(d.sessions, entry.ID)
	plan("", true)
}
