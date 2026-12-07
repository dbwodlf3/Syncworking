package agentworker

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"golang.org/x/sys/windows"
)

func nativeCandidates(dir, name string) []string {
	file := name + ".exe"
	candidates := []string{filepath.Join(dir, file)}
	npmArch, target := "x64", "x86_64"
	if runtime.GOARCH == "arm64" {
		npmArch, target = "arm64", "aarch64"
	}
	if name == "claude" {
		root := filepath.Join(dir, "node_modules", "@anthropic-ai")
		native := "claude-code-win32-" + npmArch
		return append(candidates, filepath.Join(root, native, file), filepath.Join(root, "claude-code", "node_modules", "@anthropic-ai", native, file))
	}
	root := filepath.Join(dir, "node_modules", "@openai")
	native := "codex-win32-" + npmArch
	bin := filepath.Join("vendor", target+"-pc-windows-msvc", "codex", file)
	return append(candidates, filepath.Join(root, native, bin), filepath.Join(root, "codex", "node_modules", "@openai", native, bin), filepath.Join(root, "codex", bin))
}

// The Store desktop app includes the native Codex CLI even when its
// resources directory is missing from Explorer's PATH.
func bundledCodex() string {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
		"Get-AppxPackage -Name OpenAI.Codex | Select-Object -First 1 -ExpandProperty InstallLocation")
	cmd.Dir = system
	process.HideWindow(cmd)
	out, err := cmd.Output()
	root := strings.TrimSpace(string(out))
	if err != nil || !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Join(root, "app", "resources", "codex.exe")
}
