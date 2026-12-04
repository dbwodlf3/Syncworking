package main

import (
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type nativeLabels struct {
	chooseFolder, chooseBinary, openApp, quit string
}

var nativeTranslations = map[string]nativeLabels{
	"ko":      {"프로젝트에 넣을 폴더 선택", "Syncthing 실행 파일 선택", "SyncWorking 열기", "종료"},
	"en":      {"Choose a project folder", "Choose the Syncthing executable", "Open SyncWorking", "Quit"},
	"ja":      {"プロジェクトフォルダーを選択", "Syncthing の実行ファイルを選択", "SyncWorking を開く", "終了"},
	"zh-Hans": {"选择项目文件夹", "选择 Syncthing 可执行文件", "打开 SyncWorking", "退出"},
}

func labelsForLanguage(language string) nativeLabels {
	if labels, ok := nativeTranslations[language]; ok {
		return labels
	}
	return nativeTranslations["ko"]
}

func (d *Desktop) ChooseFolder(language string) (string, error) {
	return d.ChooseProjectFolder(language, "")
}

func (d *Desktop) ChooseProjectFolder(language, directory string) (string, error) {
	dialog := d.native.Dialog.OpenFile().SetTitle(labelsForLanguage(language).chooseFolder).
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

func (d *Desktop) ChooseBinary(language string) (string, error) {
	return d.native.Dialog.OpenFile().SetTitle(labelsForLanguage(language).chooseBinary).
		CanChooseDirectories(false).CanChooseFiles(true).PromptForSingleSelection()
}

func (d *Desktop) SetTrayLanguage(language string) {
	if d.updateTrayLanguage != nil {
		labels := labelsForLanguage(language)
		application.InvokeSync(func() { d.updateTrayLanguage(labels) })
	}
}

func (d *Desktop) attachWindowsTray(window *application.WebviewWindow) {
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
	tray.SetIcon(appIcon).SetMenu(menu).OnClick(showWindow)
	tray.SetTooltip("SyncWorking")
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		event.Cancel()
		window.Hide()
	})
}
