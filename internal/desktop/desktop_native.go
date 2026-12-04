package desktop

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/dbwodlf3/Syncworking/internal/projects"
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

func (d *Desktop) PreviewProjectFolders(spaceID, projectName string, folderNames []string) (projects.FolderPreview, error) {
	return d.registry().PreviewFolders(spaceID, projectName, folderNames)
}

func folderToOpen(path string, allowParent bool) (string, error) {
	if filepath.IsAbs(path) {
		for path = filepath.Clean(path); ; path = filepath.Dir(path) {
			info, err := os.Stat(path)
			if err == nil && info.IsDir() {
				return path, nil
			}
			if !allowParent || !os.IsNotExist(err) || filepath.Dir(path) == path {
				break
			}
		}
	}
	return "", errors.New("폴더를 열 수 없습니다. 폴더 위치를 확인하세요")
}

func (d *Desktop) OpenFolder(path string, allowParent bool) (string, error) {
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

func (d *Desktop) attachWindowsTray(window *application.WebviewWindow, icon []byte) {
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
