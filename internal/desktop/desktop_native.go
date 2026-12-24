//go:build !headless

package desktop

import (
	"cmp"
	"errors"
	"os"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func (d *WindowService) OpenFolder(path string, allowParent bool) (string, error) {
	directory, err := folderToOpen(path, allowParent)
	if err != nil {
		return "", err
	}
	if err := d.launcher.OpenFile(directory); err != nil {
		return "", errors.New("파일 탐색기를 열 수 없습니다")
	}
	return directory, nil
}

// OpenGuide shows the guides of the installed version, or the latest ones for a
// build from source.
func (d *WindowService) OpenGuide() error {
	version := strings.TrimSuffix(d.releaseVersion, "+preview") // A preview has no tag.
	return d.launcher.OpenURL("https://github.com/dbwodlf3/Syncworking/blob/" + cmp.Or(version, "main") + "/docs/README.md")
}

// ChooseFolder starts in the given directory if it exists.
func (d *WindowService) ChooseFolder(directory string) (string, error) {
	return d.pickDirectory(d.labels().chooseFolder, directory)
}

func (d *WindowService) ChooseLocalCopy() (LocalCopy, error) {
	path, err := d.pickDirectory(d.labels().chooseCopy, d.joinRoot)
	if err != nil || path == "" {
		return LocalCopy{}, err
	}
	return d.previewDetachedCopy(path)
}

func (d *WindowService) pickDirectory(title, directory string) (string, error) {
	dialog := d.picker().SetTitle(title).CanChooseDirectories(true).CanChooseFiles(false)
	if info, err := os.Stat(directory); err == nil && info.IsDir() {
		dialog.SetDirectory(directory)
	}
	return pickPath(dialog)
}

// picker belongs to the window. A dialog of its own could get behind the window
// and answer for a project that is no longer on show.
func (d *WindowService) picker() *application.OpenFileDialogStruct {
	return d.native.Dialog.OpenFile().AttachToWindow(d.window)
}

// pickPath returns an empty path when the user cancels.
func pickPath(dialog interface{ PromptForSingleSelection() (string, error) }) (string, error) {
	path, err := dialog.PromptForSingleSelection()
	// Wails' Windows file picker reports cancellation as an error with no public sentinel.
	if err != nil && err.Error() == "cancelled by user" {
		return "", nil
	}
	return path, err
}

func (d *WindowService) ChooseBinary() (string, error) {
	return pickPath(d.picker().SetTitle(d.labels().chooseBinary).CanChooseDirectories(false).CanChooseFiles(true))
}

// SetNativeLanguage applies the page's language to the tray, file pickers and
// consent dialogs.
func (d *WindowService) SetNativeLanguage(language string) {
	d.setLanguage(language)
	if d.updateTrayLanguage != nil {
		labels := d.labels()
		application.InvokeSync(func() { d.updateTrayLanguage(labels) })
	}
}

// SetTrayStatus shows what waits for the person without opening the window.
func (d *WindowService) SetTrayStatus(status string) {
	if d.showTrayStatus != nil {
		d.showTrayStatus(status)
	}
}

func (d *WindowService) attachWindowsTray(window *application.WebviewWindow, icon []byte) {
	app := d.native
	showWindow := func() { bringForward(window) }
	menu := app.NewMenu()
	labels := d.labels()
	openItem := menu.Add(labels.openApp).OnClick(func(_ *application.Context) { showWindow() })
	menu.AddSeparator()
	quitItem := menu.Add(labels.quit).OnClick(func(_ *application.Context) {
		// Stopping the engines takes seconds, in which the window cannot respond.
		window.Hide()
		app.Quit()
	})
	d.updateTrayLanguage = func(labels nativeLabels) {
		openItem.SetLabel(labels.openApp)
		quitItem.SetLabel(labels.quit)
	}

	tray := app.SystemTray.New()
	tray.SetIcon(icon).SetMenu(menu).OnClick(showWindow)
	d.showTrayStatus = func(status string) { tray.SetTooltip(strings.TrimSpace("Syncworking\n" + status)) }
	tray.SetTooltip("Syncworking")
	// Wails leaves the page blank in a window that callAttention minimised.
	window.OnWindowEvent(events.Windows.WindowUnMinimise, func(*application.WindowEvent) { window.Show() })
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		event.Cancel()
		window.Hide()
	})
}
