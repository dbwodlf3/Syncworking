//go:build !headless

package desktop

import (
	"context"
	"errors"
	"log"
	"os"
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
	go d.updates.Monitor(d.planUpdate, d.restartUnattended)
	for {
		var retry <-chan time.Time
		if err != nil {
			log.Printf("restore projects after startup: %v", err)
			retry = time.After(time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-d.done:
			return
		case <-retry:
		case <-d.restoreAgain:
		}
		_, err = d.Desktop.RestoreStartupProjects()
	}
}

func (d *WindowService) RestoreStartupProjects() (DesktopState, error) {
	result := <-d.startup
	return result.state, result.err
}

type DesktopUpdateInfo struct {
	update.Info
	Version   string
	Postponed bool // No restart by itself for now.
}

var (
	errUpdateMissed  = errors.New("업데이트가 설치되지 않아 이전 버전으로 실행 중입니다. 다시 시도하거나 새 설치 파일로 업데이트하세요")
	errUpdateGivenUp = errors.New("업데이트를 여러 번 설치하지 못해 자동 재시작을 멈췄습니다. 직접 재시작하거나 새 설치 파일로 업데이트하세요")
	errUpdateNote    = errors.New("열린 프로젝트를 기록하지 못해 재시작하지 않았습니다. 디스크 공간을 확인한 뒤 다시 시도하세요")
)

func (d *WindowService) UpdateInfo() DesktopUpdateInfo {
	info := DesktopUpdateInfo{Info: d.updates.Info(), Version: d.releaseVersion}
	if info.State != update.Ready {
		return info
	}
	earlier, _ := d.readPostponedUpdate(info.Latest)
	info.Postponed = earlier.waiting()
	switch {
	case d.restarting.Load():
		// The current attempt is already counted.
	case earlier.givenUp():
		info.Error = errUpdateGivenUp.Error()
	case earlier.Attempts > 0:
		info.Error = errUpdateMissed.Error()
	}
	return info
}

func (d *WindowService) CheckUpdate() (string, error) { return d.updates.Prepare() }

// SetUnsavedInput tells whether the window shows text that a restart would lose.
func (d *WindowService) SetUnsavedInput(unsaved bool) {
	if d.unsavedInput.Swap(unsaved) != unsaved && d.updates.Info().State == update.Ready {
		d.updates.Reconsider()
	}
}

func (d *WindowService) DeferUpdate(version string) error {
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	if info := d.updates.Info(); info.State != update.Ready || version != info.Latest {
		return update.ErrNotReady
	}
	release, err := d.registry().LockFolderChanges()
	if err != nil {
		return err
	}
	defer release()
	if err := d.postponeUpdate(version, 6*time.Hour); err != nil {
		return err
	}
	d.updates.Reconsider()
	return nil
}

// planUpdate waits for a restart that is under way, which keeps the receiver
// closed itself.
func (d *WindowService) planUpdate(version string) (automatic bool, waiting string) {
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	return d.Desktop.planUpdate(version)
}

// ApplyUpdate restarts into a prepared version. If that would cut something
// short, it says so and the person can still choose ApplyUpdateAnyway.
func (d *WindowService) ApplyUpdate(version string) error { return d.restartNow(version, false) }

func (d *WindowService) ApplyUpdateAnyway(version string) error { return d.restartNow(version, true) }

func (d *WindowService) restartNow(version string, confirmed bool) error {
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	waiting := d.receiving.isClosed()
	d.receiving.setClosed(true) // From here on nothing new may start.
	var err error
	if reasons := d.interruptions(); len(reasons) != 0 && !confirmed {
		err = codedError{"work-running", reasons.describe()}
	} else {
		err = d.applyUpdate(version, false)
	}
	if err != nil {
		d.receiving.setClosed(waiting)
		d.updates.Reconsider()
	}
	return err
}

func (d *WindowService) restartUnattended(version string) error {
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	return d.applyUpdate(version, true)
}

// Call with updateMu held.
func (d *WindowService) applyUpdate(version string, automatic bool) error {
	// The main thread answers this and can itself wait for a lock taken below
	// while the app closes.
	hidden := d.windowHidden != nil && d.windowHidden()
	d.restarting.Store(true)
	var undo func() error
	err := d.updates.Restart(version, func() error {
		startHidden(hidden)
		var err error
		undo, err = d.saveUpdateProjects(version, automatic)
		if err != nil && !errors.Is(err, errUpdatePostponed) {
			log.Printf("app update: %v", err)
			return errUpdateNote
		}
		return err
	})
	if err == nil {
		return nil
	}
	d.restarting.Store(false)
	if undo != nil {
		if err := undo(); err != nil {
			log.Printf("app update: %v", err)
		}
	}
	if errors.Is(err, errUpdatePostponed) {
		return update.ErrDeferred
	}
	return err
}

// The next build inherits this through the update helper. A window that was out
// of sight must not open over the work of someone who did not ask for it.
const hiddenStart = "SYNCWORKING_START_HIDDEN"

func startHidden(hidden bool) {
	if hidden {
		os.Setenv(hiddenStart, "1")
	} else {
		os.Unsetenv(hiddenStart)
	}
}

func startsHidden() bool {
	defer os.Unsetenv(hiddenStart)
	return os.Getenv(hiddenStart) == "1"
}
