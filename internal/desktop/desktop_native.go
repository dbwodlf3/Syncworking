//go:build !headless

package desktop

import (
	"errors"
	"os"
	"os/exec"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type nativeLabels struct {
	chooseFolder, chooseBinary, openApp, quit, chooseCopy string
}

var nativeTranslations = map[string]nativeLabels{
	"ko":      {"프로젝트에 넣을 폴더 선택", "Syncthing 실행 파일 선택", "SyncWorking 열기", "종료", "연결 해제한 프로젝트의 폴더 선택"},
	"en":      {"Choose a project folder", "Choose the Syncthing executable", "Open SyncWorking", "Quit", "Choose a disconnected project folder"},
	"ja":      {"プロジェクトフォルダーを選択", "Syncthing の実行ファイルを選択", "SyncWorking を開く", "終了", "接続を解除したプロジェクトフォルダーを選択"},
	"zh-Hans": {"选择项目文件夹", "选择 Syncthing 可执行文件", "打开 SyncWorking", "退出", "选择已断开连接的项目文件夹"},
}

func labelsForLanguage(language string) nativeLabels {
	if labels, ok := nativeTranslations[language]; ok {
		return labels
	}
	return nativeTranslations["ko"]
}

func (d *WindowService) ChooseFolder(language string) (string, error) {
	return d.ChooseProjectFolder(language, "")
}

func (d *WindowService) OpenFolder(path string, allowParent bool) (string, error) {
	directory, err := folderToOpen(path, allowParent)
	if err != nil {
		return "", err
	}
	// Pass the literal directory as one argument, including spaces and dollar signs.
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("explorer.exe", directory)
	case "darwin":
		command = exec.Command("open", "-a", "Finder", directory)
	default:
		command = exec.Command("xdg-open", directory)
	}
	if err := command.Start(); err != nil {
		return "", errors.New("파일 탐색기를 열 수 없습니다")
	}
	go command.Wait()
	return directory, nil
}

func (d *WindowService) ChooseProjectFolder(language, directory string) (string, error) {
	return d.pickDirectory(labelsForLanguage(language).chooseFolder, directory)
}

func (d *WindowService) ChooseLocalCopy(language string) (LocalCopy, error) {
	path, err := d.pickDirectory(labelsForLanguage(language).chooseCopy, d.joinRoot)
	if err != nil || path == "" {
		return LocalCopy{}, err
	}
	return d.previewDetachedCopy(path)
}

func (d *WindowService) pickDirectory(title, directory string) (string, error) {
	dialog := d.native.Dialog.OpenFile().SetTitle(title).
		CanChooseDirectories(true).CanChooseFiles(false)
	if info, err := os.Stat(directory); err == nil && info.IsDir() {
		dialog.SetDirectory(directory)
	}
	path, err := dialog.PromptForSingleSelection()
	// Wails' Windows file picker reports cancellation as an error with no public sentinel.
	if err != nil && err.Error() == "cancelled by user" {
		return "", nil
	}
	return path, err
}

func (d *WindowService) ChooseBinary(language string) (string, error) {
	return d.native.Dialog.OpenFile().SetTitle(labelsForLanguage(language).chooseBinary).
		CanChooseDirectories(false).CanChooseFiles(true).PromptForSingleSelection()
}

func (d *WindowService) SetTrayLanguage(language string) {
	if d.updateTrayLanguage != nil {
		labels := labelsForLanguage(language)
		application.InvokeSync(func() { d.updateTrayLanguage(labels) })
	}
}

func (d *WindowService) attachWindowsTray(window *application.WebviewWindow, icon []byte) {
	app := d.native
	showWindow := func() {
		if window.IsMinimised() {
			window.UnMinimise()
		}
		window.Show()
		window.Focus()
	}
	menu := app.NewMenu()
	labels := labelsForLanguage("ko")
	openItem := menu.Add(labels.openApp).OnClick(func(_ *application.Context) { showWindow() })
	menu.AddSeparator()
	quitItem := menu.Add(labels.quit).OnClick(func(_ *application.Context) { app.Quit() })
	d.updateTrayLanguage = func(labels nativeLabels) {
		openItem.SetLabel(labels.openApp)
		quitItem.SetLabel(labels.quit)
	}

	tray := app.SystemTray.New()
	tray.SetIcon(icon).SetMenu(menu).OnClick(showWindow)
	tray.SetTooltip("SyncWorking")
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		event.Cancel()
		window.Hide()
	})
}
