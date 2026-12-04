package main

import (
	"embed"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed frontend/*
var assets embed.FS

//go:embed frontend/icon.png
var appIcon []byte

//go:embed stignore.template
var ignoreTemplate string

func main() {
	config, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	root := filepath.Join(config, "Syncworking")
	profiles, library := filepath.Join(root, "profiles"), filepath.Join(root, "projects")
	for _, directory := range []string{profiles, library} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			log.Fatal(err)
		}
	}
	profiles, err = filepath.EvalSymlinks(profiles)
	if err != nil {
		log.Fatal(err)
	}
	service := &Desktop{
		root: profiles, joinRoot: filepath.Join(home, "Syncworking"), library: library,
		sessions: make(map[string]*App), failures: make(map[string]string), done: make(chan struct{}),
		lastProjectPath: filepath.Join(root, "last-project.json"),
		loginLaunch:     runtime.GOOS == "windows" && len(os.Args) == 2 && os.Args[1] == "--windows-login",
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
	}
	frontend, err := fs.Sub(assets, "frontend")
	if err != nil {
		log.Fatal(err)
	}
	app := application.New(application.Options{
		Name: "SyncWorking", Description: "LAN project collaboration powered by Syncthing",
		Icon:       appIcon,
		Services:   []application.Service{application.NewService(service)},
		Assets:     application.AssetOptions{Handler: application.AssetFileServerFS(frontend)},
		OnShutdown: service.shutdown,
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	service.native = app
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "SyncWorking", Width: 1130, Height: 800, MinWidth: 635, MinHeight: 500, URL: "/",
		Frameless: runtime.GOOS == "windows",
		Windows:   application.WindowsWindow{NonClientRegionSupport: true},
	})
	if runtime.GOOS == "windows" {
		service.attachWindowsTray(window)
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
