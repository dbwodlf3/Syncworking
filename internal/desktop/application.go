//go:build !headless

package desktop

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/dbwodlf3/Syncworking/internal/update"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type WindowService struct {
	*Desktop
	native             *application.App
	updates            *update.Manager
	updateMu           sync.Mutex
	remoteSetupMu      sync.Mutex
	remoteSetupOnce    sync.Once
	startup            chan startupProjectsResult
	updateTrayLanguage func(nativeLabels)
}

type windowLauncher struct {
	*application.BrowserManager
	*application.EnvironmentManager
}

func NewApplication(frontend fs.FS, icon []byte, ignoreTemplate, version string) (*application.App, *WindowService, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	root := filepath.Join(config, "Syncworking")
	profiles, library := filepath.Join(root, "profiles"), filepath.Join(root, "projects")
	for _, directory := range []string{profiles, library} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return nil, nil, err
		}
	}
	profiles, err = filepath.EvalSymlinks(profiles)
	if err != nil {
		return nil, nil, err
	}
	service := &Desktop{
		root: profiles, joinRoot: filepath.Join(home, "Syncworking"), library: library,
		ignoreTemplate: ignoreTemplate, releaseVersion: version,
		sessions: make(map[string]*App), failures: make(map[string]string), done: make(chan struct{}),
		lastProjectPath: filepath.Join(root, "last-project.json"),
		loginLaunch:     runtime.GOOS == "windows" && len(os.Args) == 2 && os.Args[1] == "--windows-login",
	}
	if runtime.GOOS == "windows" {
		service.peerViewer = service.moonlightCommand
	}
	service.nearby, err = newNearbyDiscovery(root)
	if err != nil {
		log.Printf("nearby discovery: %v", err)
		service.nearbyError = "주변 기기 검색을 시작할 수 없습니다."
	} else {
		service.nearby.direct, err = startDirectInbox(service.nearby)
		if err != nil {
			log.Printf("direct invitations: %v", err)
		}
		go service.nearby.run(service.done)
	}
	go service.monitor()
	go service.monitorFileConflicts()
	service.agentServer, err = startAgentAPI(service, root, agentAPIPort)
	if err != nil {
		log.Printf("agent API: %v", err)
	} else if service.stopReceiver, err = service.startReceiver(root, true); err != nil {
		log.Printf("agent receiver: %v", err)
	}
	service.agentSetupUnavailable = service.stopReceiver == nil
	app := application.New(application.Options{
		Name: "SyncWorking", Description: "LAN project collaboration powered by Syncthing",
		Icon:       icon,
		Assets:     application.AssetOptions{Handler: application.AssetFileServerFS(frontend)},
		OnShutdown: service.shutdown,
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	service.launcher = windowLauncher{app.Browser, app.Env}
	updates, err := update.New(version, app.Updater)
	if err != nil {
		service.shutdown()
		return nil, nil, err
	}
	app.OnShutdown(updates.Close)
	ui := &WindowService{Desktop: service, native: app, updates: updates, startup: make(chan startupProjectsResult, 1)}
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "SyncWorking", Width: 1130, Height: 800, MinWidth: 635, MinHeight: 500, URL: "/",
		Frameless: runtime.GOOS == "windows",
		Windows:   application.WindowsWindow{NonClientRegionSupport: true},
	})
	if runtime.GOOS == "windows" {
		ui.attachWindowsTray(window, icon)
	}
	return app, ui, nil
}
