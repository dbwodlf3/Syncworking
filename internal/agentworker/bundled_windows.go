package agentworker

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows/registry"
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
	for _, pkg := range []string{filepath.Join(root, native), filepath.Join(root, "codex", "node_modules", "@openai", native), filepath.Join(root, "codex")} {
		vendor := filepath.Join(pkg, "vendor", target+"-pc-windows-msvc")
		// Older packages used a codex directory in place of bin.
		candidates = append(candidates, filepath.Join(vendor, "bin", file), filepath.Join(vendor, "codex", file))
	}
	return candidates
}

// The Store desktop app includes the native Codex CLI even when its
// resources directory is missing from Explorer's PATH. Windows keeps the
// packages of this account in the registry, so no PowerShell has to start.
func bundledCodex() string {
	const packages = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
	list, err := registry.OpenKey(registry.CURRENT_USER, packages, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return ""
	}
	defer list.Close()
	names, _ := list.ReadSubKeyNames(-1)
	for _, name := range names {
		if !strings.HasPrefix(name, "OpenAI.Codex_") {
			continue
		}
		app, err := registry.OpenKey(list, name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		root, _, err := app.GetStringValue("PackageRootFolder")
		app.Close()
		exe := filepath.Join(root, "app", "resources", "codex.exe")
		// An update can leave the entry of the former version for a while.
		if _, missing := os.Stat(exe); err == nil && missing == nil {
			return exe
		}
	}
	return ""
}
