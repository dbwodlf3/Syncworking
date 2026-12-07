//go:build !headless

package desktop

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/update"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type startupProjectsResult struct {
	state DesktopState
	err   error
}

// Restore synchronization before checking for another update, even if the
// webview is hidden. The first UI caller receives the initial selection.
func (d *WindowService) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	go d.runStartup(ctx)
	return nil
}

func (d *WindowService) runStartup(ctx context.Context) {
	state, err := d.Desktop.RestoreStartupProjects()
	d.startup <- startupProjectsResult{state, err}
	close(d.startup)
	go d.updates.Monitor(func(version string) error { return d.applyUpdate(version, true) })
	for err != nil {
		log.Printf("restore projects after startup: %v", err)
		select {
		case <-ctx.Done():
			return
		case <-d.done:
			return
		case <-time.After(time.Minute):
			_, err = d.Desktop.RestoreStartupProjects()
		}
	}
}

func (d *WindowService) RestoreStartupProjects() (DesktopState, error) {
	result := <-d.startup
	return result.state, result.err
}

type DesktopUpdateInfo struct {
	update.Info
	Automatic bool
	Postponed bool
}

func (d *WindowService) UpdateInfo() DesktopUpdateInfo {
	info := DesktopUpdateInfo{Info: d.updates.Info()}
	if info.Supported {
		info.Automatic, _ = d.hasJoinedProject()
		if info.ReadyVersion != "" {
			info.Postponed, _ = d.updatePostponed(info.ReadyVersion)
		}
	}
	return info
}

func (d *WindowService) CheckUpdate() (string, error) { return d.updates.Prepare() }

func (d *WindowService) DeferUpdate(version string) error {
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	if version == "" || version != d.updates.Info().ReadyVersion {
		return errors.New("the requested update is not ready")
	}
	release, err := d.registry().LockFolderChanges()
	if err != nil {
		return err
	}
	defer release()
	return d.postponeUpdate(version, 6*time.Hour)
}

func (d *WindowService) ApplyUpdate(version string) error { return d.applyUpdate(version, false) }

func (d *WindowService) applyUpdate(version string, automatic bool) error {
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	if automatic {
		due, err := d.automaticUpdateDue(version)
		if err != nil {
			return err
		}
		if !due {
			return update.ErrDeferred
		}
	}
	var undo func() error
	err := d.updates.Restart(version, func() error {
		var err error
		undo, err = d.saveUpdateProjects(version, automatic)
		return err
	})
	if err != nil && undo != nil {
		err = errors.Join(err, undo())
	}
	if automatic && (errors.Is(err, errUpdateAdmission) || errors.Is(err, errUpdatePostponed)) {
		return update.ErrDeferred
	}
	return err
}
