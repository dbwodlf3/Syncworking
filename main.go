//go:build !headless

package main

import (
	"embed"
	"io/fs"
	"log"

	"github.com/dbwodlf3/Syncworking/internal/desktop"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
)

//go:embed frontend/*
var assets embed.FS

// Wails loads Windows icon group 3 for the taskbar window.
//go:generate go run github.com/tc-hib/go-winres@v0.3.3 make --in packaging/windows/winres.json --arch amd64

//go:embed frontend/icon.png
var appIcon []byte

// Desktop keeps the main.Desktop method names used by the frontend.
type Desktop struct{ *desktop.WindowService }

func main() {
	// The update helper must not start discovery, a GUI, or a sync engine.
	updater.HandleHelperMode()
	if runMCP() {
		return
	}
	frontend, err := fs.Sub(assets, "frontend")
	if err != nil {
		log.Fatal(err)
	}
	app, service, err := desktop.NewApplication(frontend, appIcon, ignoreTemplate, releaseVersion)
	if err != nil {
		log.Fatal(err)
	}
	app.RegisterService(application.NewService(&Desktop{service}))
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
