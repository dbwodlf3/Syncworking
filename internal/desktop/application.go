//go:build !headless

package desktop

import (
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"github.com/dbwodlf3/Syncworking/internal/update"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type WindowService struct {
	*Desktop
	native             *application.App
	window             application.Window
	updates            *update.Manager
	updateMu           sync.Mutex
	restarting         atomic.Bool
	windowHidden       func() bool
	remoteSetupQueue   sync.Mutex
	remoteSetup        []string // Installer selections the page has not taken yet.
	startup            chan startupProjectsResult
	updateTrayLanguage func(nativeLabels)
	showTrayStatus     func(string)
}

// windowLauncher opens files by their literal path. Wails would read "$name" in
// a path as a variable.
type windowLauncher struct{ browser *application.BrowserManager }

func (l windowLauncher) OpenFile(path string) error     { return openPath(path) }
func (l windowLauncher) ShowInFolder(path string) error { return showInFolder(path) }
func (l windowLauncher) OpenURL(url string) error       { return l.browser.OpenURL(url) }

func (d *Desktop) serveAgents(root string) {
	var err error
	if d.agentServer, err = listenForAgents(d, root); err != nil {
		log.Printf("agent API: %v", err)
	} else if d.stopReceiver, err = d.startReceiver(root, true); err != nil {
		log.Printf("agent receiver: %v", err)
	}
	d.agentSetupUnavailable = d.stopReceiver == nil
}

// Another account on this computer may hold the usual port. Local clients read
// the actual port from the state directory, so any free one serves them.
func listenForAgents(d *Desktop, root string) (*http.Server, error) {
	server, err := startAgentAPI(d, root, agentAPIPort)
	if err == nil {
		return server, nil
	}
	log.Printf("agent API on the usual port: %v", err)
	return startAgentAPI(d, root, "0")
}

func NewApplication(root string, frontend fs.FS, icon []byte, ignoreTemplate, version string) (*application.App, *WindowService, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	profiles, library := filepath.Join(root, "profiles"), filepath.Join(root, "projects")
	for _, directory := range []string{profiles, library} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return nil, nil, err
		}
	}
	profiles, err = realpath.ResolveKeepingDrive(profiles)
	if err != nil {
		return nil, nil, err
	}
	service := &Desktop{
		root: profiles, joinRoot: filepath.Join(home, "Syncworking"), library: library, stateDir: root,
		ignoreTemplate: ignoreTemplateFor(runtime.GOOS, ignoreTemplate), releaseVersion: version,
		sessions: make(map[string]*App), failures: make(map[string]sessionFailure), done: make(chan struct{}),
		lastProjectPath: filepath.Join(root, "last-project.json"),
		languagePath:    languageFile(root),
		language:        storedLanguage(root),
		restoreAgain:    make(chan struct{}, 1),
	}
	service.loginLaunch.Store(LoginLaunch(os.Args[1:]))
	if runtime.GOOS == "windows" {
		service.peerViewer = service.moonlightCommand
		service.prepareSSHClient = ensureSSHClient
	}
	service.sshAccount = localSSHAccount
	service.nearby, err = newNearbyDiscovery(root)
	if err != nil {
		log.Printf("nearby discovery: %v", err)
		service.nearbyError = "주변 기기 검색을 시작할 수 없습니다."
	} else {
		go service.nearby.run(service.done, service.registerSecretInbox, service.registerRunInbox)
	}
	app := application.New(application.Options{
		Name: "Syncworking", Description: "LAN project collaboration powered by Syncthing",
		Icon:       icon,
		Assets:     application.AssetOptions{Handler: application.AssetFileServerFS(frontend)},
		OnShutdown: service.shutdown,
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	service.launcher = windowLauncher{app.Browser}
	updates, err := update.New(version, app.Updater, func() { app.Event.Emit("update-changed") })
	if err != nil {
		service.shutdown()
		return nil, nil, err
	}
	app.OnShutdown(updates.Close)
	ui := &WindowService{Desktop: service, native: app, updates: updates, startup: make(chan startupProjectsResult, 1), remoteSetup: InstallerSelection(os.Args[1:])}
	// The title bar continues the dock and sidebar, which use --rail in style.css.
	frame := &application.WindowTheme{TitleBarColour: application.NewRGBPtr(0xf3, 0xf6, 0xf7)}
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Syncworking", Width: 1130, Height: 800, MinWidth: 635, MinHeight: 500, URL: "/",
		Hidden: startsHidden() || service.loginLaunch.Load(),
		Windows: application.WindowsWindow{
			Theme:       application.Light,
			CustomTheme: application.ThemeSettings{LightModeActive: frame, LightModeInactive: frame},
		},
	})
	ui.window = window
	ui.windowHidden = func() bool { return !window.IsVisible() || window.IsMinimised() }
	if runtime.GOOS == "windows" {
		ui.attachWindowsTray(window, icon)
	}
	ui.answerLaunches(window)
	service.callAttention = func() { callAttention(window) }
	go service.monitor()
	go service.monitorFileConflicts()
	// Agents and later launches can call as soon as the server listens, so
	// start it after the window and launcher are in place.
	service.serveAgents(root)
	return app, ui, nil
}
