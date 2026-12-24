//go:build !headless

package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/desktop"
	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/taskmcp"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
)

//go:embed frontend/*
var assets embed.FS

// Wails loads Windows icon group 3 for the taskbar window.
//go:generate go run github.com/tc-hib/go-winres@v0.3.3 make --in packaging/windows/winres.json --arch amd64 --file-version "$RELEASE_TAG" --product-version "$RELEASE_TAG"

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
	// The installer does this before it removes the app. The app updates itself,
	// so it can be newer than its installer and has to keep this option.
	if slices.Equal(os.Args[1:], []string{"--before-uninstall"}) {
		if err := desktop.RemoveLoginStart(); err != nil {
			log.Fatal(err)
		}
		return
	}
	config, err := os.UserConfigDir()
	root := filepath.Join(config, "Syncworking")
	if err == nil {
		err = runSingleDesktopInstance(root, runDesktop, showRunningWindow, 30*time.Second)
	}
	if err != nil {
		desktop.ReportStartupError(root, err)
		log.Fatal(err)
	}
}

// runSingleDesktopInstance starts the app or, when it already runs, has it show
// its window. An app that is still starting answers shortly, and one that is
// quitting releases the lock, so keep trying both for a while.
func runSingleDesktopInstance(root string, run, show func(string) error, patience time.Duration) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	// Keep the file in place so overlapping launches always lock the same file.
	lock, err := os.OpenFile(filepath.Join(root, "desktop.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	for started := time.Now(); ; time.Sleep(200 * time.Millisecond) {
		locked, err := process.TryLock(lock)
		if err != nil {
			return err
		}
		if locked {
			return run(root)
		}
		switch err, waited := show(root), time.Since(started); {
		case err == nil:
			return nil
		case errors.Is(err, agentapi.ErrEarlierVersion) && waited > patience/6:
			return err // It answers, so waiting longer changes nothing.
		case waited > patience:
			return fmt.Errorf("%w: %w", desktop.ErrNotResponding, err)
		}
	}
}

func showRunningWindow(root string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if desktop.LoginLaunch(os.Args[1:]) {
		return taskmcp.ResumeAtLogin(ctx, root)
	}
	desktop.AllowForeground()
	return taskmcp.ShowWindow(ctx, root, desktop.InstallerSelection(os.Args[1:]))
}

// logToFile keeps service messages beside the app's local data. A Windows build
// has no console to print them to.
func logToFile(root string) {
	const limit = 1 << 20
	path := filepath.Join(root, "desktop.log")
	if info, err := os.Stat(path); err == nil && info.Size() > limit {
		_ = os.Rename(path, path+".old")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		log.Printf("open the log file: %v", err)
		return
	}
	log.SetOutput(io.MultiWriter(file, os.Stderr))
}

func runDesktop(root string) error {
	logToFile(root)
	frontend, err := fs.Sub(assets, "frontend")
	if err != nil {
		return err
	}
	app, service, err := desktop.NewApplication(root, frontend, appIcon, ignoreTemplate, releaseVersion)
	if err != nil {
		return err
	}
	app.RegisterService(application.NewServiceWithOptions(&Desktop{service}, application.ServiceOptions{MarshalError: desktop.MarshalError}))
	return app.Run()
}
