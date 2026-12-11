//go:build !headless

package main

import (
	"embed"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/desktop"
	"github.com/dbwodlf3/Syncworking/internal/process"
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
	if runSubcommand() {
		return
	}
	config, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	if err := runSingleDesktopInstance(filepath.Join(config, "Syncworking"), runDesktop); err != nil {
		log.Fatal(err)
	}
}

func runSingleDesktopInstance(root string, run func(string) error) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	// Keep the file in place so overlapping launches always lock the same file.
	lock, err := os.OpenFile(filepath.Join(root, "desktop.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if locked, err := process.TryLock(lock); err != nil || !locked {
		return err
	}
	return run(root)
}

func runDesktop(root string) error {
	frontend, err := fs.Sub(assets, "frontend")
	if err != nil {
		return err
	}
	app, service, err := desktop.NewApplication(root, frontend, appIcon, ignoreTemplate, releaseVersion)
	if err != nil {
		return err
	}
	app.RegisterService(application.NewService(&Desktop{service}))
	return app.Run()
}
