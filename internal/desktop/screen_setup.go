//go:build !headless

package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
)

type screenTool struct {
	name, packageID, directory, executable string
}

var screenTools = []screenTool{
	{"Moonlight", "MoonlightGameStreamingProject.Moonlight", "Moonlight Game Streaming", "Moonlight.exe"},
	{"Sunshine", "LizardByte.Sunshine", "Sunshine", "sunshine.exe"},
}

const openSSHTool = "OpenSSH"

// InstallerSelection reads the tools chosen in the interactive installer.
// Only these explicit choices start a setup when the app opens.
func InstallerSelection(args []string) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	var selected []string
	for _, tool := range screenTools {
		if slices.Contains(args, "--install-"+tool.name+"=1") {
			selected = append(selected, tool.name)
		}
	}
	if slices.Contains(args, "--setup-ssh-server=1") {
		selected = append(selected, openSSHTool)
	}
	return selected
}

func (d *WindowService) InstallScreenTool(name string) error {
	if runtime.GOOS != "windows" {
		return errors.New("원격 화면은 Windows 데스크톱에서 열 수 있습니다")
	}
	index := slices.IndexFunc(screenTools, func(tool screenTool) bool { return tool.name == name })
	if index < 0 {
		return errors.New("설치할 수 없는 원격 화면 도구입니다")
	}
	tool := screenTools[index]
	d.installMu.Lock()
	defer d.installMu.Unlock()
	path, err := d.screenToolPath(tool.directory, tool.executable)
	if err != nil {
		return err
	}
	if path == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		if err := d.installWithWinGet(ctx, tool); err != nil {
			return err
		}
		if name == "Moonlight" {
			path, err = d.screenToolPath(tool.directory, tool.executable)
			if err != nil {
				return err
			}
			if path == "" {
				return errors.New("Program Files의 기본 설치 위치에서 Moonlight를 찾을 수 없습니다")
			}
		}
	}
	if name == "Sunshine" {
		return d.launcher.OpenURL("https://localhost:47990/pin")
	}
	return nil
}

func (d *Desktop) installWithWinGet(ctx context.Context, tool screenTool) error {
	unavailable := errors.New("Windows 앱 설치 관리자에서 WinGet을 설치하거나 업데이트하세요")
	local, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(local) {
		return unavailable
	}
	// Use App Installer's own execution alias, independent of PATH and the project directory.
	shares, err := d.registeredProgramRoots()
	if err != nil {
		return err
	}
	alias := filepath.Join(local, "Microsoft", "WindowsApps", "Microsoft.DesktopAppInstaller_8wekyb3d8bbwe", "winget.exe")
	path, ok := process.UnsharedPath(alias, append(shares, d.root))
	if !ok {
		return unavailable
	}
	cmd := exec.CommandContext(ctx, path, "install", "--id", tool.packageID,
		"--exact", "--source", "winget", "--no-upgrade", "--silent", "--disable-interactivity",
		"--accept-package-agreements", "--accept-source-agreements")
	cmd.Dir = filepath.Dir(path)
	process.HideWindow(cmd)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s 설치 시간이 초과됐습니다. 다시 시도하세요", tool.name)
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return unavailable
		}
		code := uint32(exit.ExitCode())
		// --no-upgrade returns PACKAGE_ALREADY_INSTALLED for an existing installation.
		if code != 0x8a150061 {
			return fmt.Errorf("%s 설치를 완료하지 못했습니다 (WinGet 0x%08X)", tool.name, code)
		}
	}
	return nil
}
