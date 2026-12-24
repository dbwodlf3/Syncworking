//go:build !headless

package desktop

import (
	"errors"
	"slices"
	"sync/atomic"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// ErrNotResponding means that another process owns this account's projects
// and neither showed its window nor quit.
var ErrNotResponding = errors.New("the running Syncworking app is not responding")

// answerLaunches lets a second launch reach this window through the local API.
func (d *WindowService) answerLaunches(window *application.WebviewWindow) {
	var loaded atomic.Bool
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) { loaded.Store(true) })
	d.openWindow = func(setup []string) error {
		if !loaded.Load() {
			return errors.New("the window is still opening")
		}
		d.requestRemoteSetup(setup)
		bringForward(window)
		if len(setup) > 0 {
			d.native.Event.Emit("remote-setup")
		}
		return nil
	}
}

func bringForward(window *application.WebviewWindow) {
	if window.IsMinimised() {
		window.UnMinimise()
	}
	window.Show()
	window.Focus()
}

func startupErrorText(root string, err error) string {
	labels := labelsForLanguage(storedLanguage(root))
	switch {
	case errors.Is(err, ErrNotResponding):
		return labels.notResponding
	case errors.Is(err, agentapi.ErrEarlierVersion):
		return labels.earlierVersion
	}
	return labels.startFailed + "\n\n" + err.Error()
}

// requestRemoteSetup queues tools for the page. Another version's installer may name tools unknown here.
func (d *WindowService) requestRemoteSetup(tools []string) {
	d.remoteSetupQueue.Lock()
	defer d.remoteSetupQueue.Unlock()
	for _, tool := range tools {
		known := tool == openSSHTool || slices.ContainsFunc(screenTools, func(s screenTool) bool { return s.name == tool })
		if known && !slices.Contains(d.remoteSetup, tool) {
			d.remoteSetup = append(d.remoteSetup, tool)
		}
	}
}

// TakeRemoteInstallSelection returns each selection once, so reloading the
// webview does not replay the setup.
func (d *WindowService) TakeRemoteInstallSelection() []string {
	d.remoteSetupQueue.Lock()
	defer d.remoteSetupQueue.Unlock()
	selected := d.remoteSetup
	d.remoteSetup = nil
	return selected
}
