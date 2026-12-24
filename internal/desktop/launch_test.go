//go:build !headless

package desktop

import (
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/taskmcp"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type guideLauncher struct {
	fileLauncher
	url string
}

func (l *guideLauncher) OpenURL(url string) error {
	l.url = url
	return nil
}

func TestGuideMatchesTheInstalledVersion(t *testing.T) {
	for version, tag := range map[string]string{"": "main", "v1.2.3": "v1.2.3", "v1.2.3+preview": "v1.2.3"} {
		opened := &guideLauncher{}
		window := &WindowService{Desktop: &Desktop{releaseVersion: version, launcher: opened}}
		if err := window.OpenGuide(); err != nil || !strings.HasSuffix(opened.url, "/blob/"+tag+"/docs/README.md") {
			t.Fatal(version, opened.url, err)
		}
	}
}

func TestSecondLaunchReachesRunningWindow(t *testing.T) {
	window := &WindowService{}
	var shown int
	d := &Desktop{root: t.TempDir(), library: t.TempDir()}
	d.openWindow = func(setup []string) error {
		shown++
		window.requestRemoteSetup(setup)
		return nil
	}
	state, _ := mcpTestAPI(t, d)
	if err := taskmcp.ShowWindow(t.Context(), state, []string{"Moonlight", "OpenSSH"}); err != nil {
		t.Fatal(err)
	}
	// A repeated or unknown selection must not add another setup.
	if err := taskmcp.ShowWindow(t.Context(), state, []string{"OpenSSH", "Unknown"}); err != nil {
		t.Fatal(err)
	}
	if got := window.TakeRemoteInstallSelection(); shown != 2 || !slices.Equal(got, []string{"Moonlight", "OpenSSH"}) {
		t.Fatalf("window shown %d times with setup %v", shown, got)
	}
	if got := window.TakeRemoteInstallSelection(); len(got) != 0 {
		t.Fatalf("replayed installer selection %v", got)
	}
	d.openWindow = func([]string) error { return errors.New("the window is still opening") }
	if err := taskmcp.ShowWindow(t.Context(), state, nil); err == nil {
		t.Fatal("reported a window that is not open yet")
	}
}

func TestLaunchByWindowsReachesTheRunningApp(t *testing.T) {
	d := testDesktop(t)
	d.lastProjectPath, d.restoreAgain = filepath.Join(t.TempDir(), "last-project.json"), make(chan struct{}, 1)
	d.openWindow = func([]string) error { return errors.New("nobody has asked for the window") }
	d.rememberLastProject(registerAgentProject(t, d, "Shared project").ID, "absent engine")
	window := &WindowService{Desktop: d, startup: make(chan startupProjectsResult, 1)}
	if err := window.ServiceStartup(t.Context(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := window.RestoreStartupProjects(); err != nil {
		t.Fatal("a person's launch opened the project", err)
	}
	state, _ := mcpTestAPI(t, d)
	if err := taskmcp.ResumeAtLogin(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); !d.restoreFailed.Load(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the running app did not try to open the project")
		}
	}
}

func TestWindowRequestNeedsDesktopAndManagementAccess(t *testing.T) {
	const path = "/api/v1/window/show"
	headless := &Desktop{root: t.TempDir(), library: t.TempDir()}
	credentialRequest(t, headless, "manage-token", "POST", path, agentapi.ShowWindow{}, http.StatusNotFound, nil)
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), openWindow: func([]string) error {
		t.Error("the reporting token reached the window")
		return nil
	}}
	credentialRequest(t, d, "test-token", "POST", path, agentapi.ShowWindow{}, http.StatusForbidden, nil)
}

func TestAgentAPIUsesFreePortWhenTheUsualOneIsTaken(t *testing.T) {
	// Hold the usual port unless something on this computer already does.
	if other, err := net.Listen("tcp4", "127.0.0.1:"+agentAPIPort); err == nil {
		defer other.Close()
	}
	state := t.TempDir()
	d := &Desktop{root: t.TempDir(), library: t.TempDir(), openWindow: func([]string) error { return nil }}
	server, err := listenForAgents(d, state)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if port, err := agentapi.Port(state); err != nil || port == agentapi.DefaultPort || !strings.HasPrefix(server.Addr, "127.0.0.1:") {
		t.Fatalf("local API at %s, recorded port %d, %v", server.Addr, port, err)
	}
	if err := taskmcp.ShowWindow(t.Context(), state, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMatchLanguage(t *testing.T) {
	for want, tags := range map[string][]string{
		"ko":      {"ko-KR", "en-US"},
		"ja":      {"fr-FR", "ja"},
		"zh-Hans": {"zh-CN"},
		"en":      {"", "de_DE.UTF-8"},
	} {
		if got := matchLanguage(tags); got != want {
			t.Errorf("language for %v = %q, want %q", tags, got, want)
		}
	}
	if matchLanguage([]string{"zh_TW.UTF-8"}) != "zh-Hans" {
		t.Error("Chinese systems should not fall back to English")
	}
}

func TestLanguageSurvivesRestart(t *testing.T) {
	root := t.TempDir()
	system := labelsForLanguage(storedLanguage(root))
	if system != labelsForLanguage("") {
		t.Fatal("the first start did not follow the system language")
	}
	for _, language := range []string{"ja", "zh-Hans"} {
		d := &Desktop{languagePath: languageFile(root)}
		d.setLanguage(language)
		next := &Desktop{language: storedLanguage(root)}
		if next.labels() != nativeTranslations[language] {
			t.Fatalf("the next start does not use %s", language)
		}
		if text := startupErrorText(root, ErrNotResponding); text != nativeTranslations[language].notResponding {
			t.Fatalf("startup error in another language: %s", text)
		}
		if text := startupErrorText(root, agentapi.ErrEarlierVersion); text == "" || text != nativeTranslations[language].earlierVersion {
			t.Fatalf("earlier version in another language: %s", text)
		}
	}
}
