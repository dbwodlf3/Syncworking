package agentworker

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCodexNpmNativeExecutables(t *testing.T) {
	arch, target := "x64", "x86_64"
	if runtime.GOARCH == "arm64" {
		arch, target = "arm64", "aarch64"
	}
	for _, layout := range []string{"bin", "codex"} {
		t.Run(layout, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "node_modules", "@openai", "codex", "node_modules", "@openai",
				"codex-win32-"+arch, "vendor", target+"-pc-windows-msvc", layout, "codex.exe")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0700); err != nil {
				t.Fatal(err)
			}
			if got, ok := findInstallation("codex", []string{dir}, nil); !ok || got.Path != path {
				t.Fatal("missed the native CLI in this npm installation")
			}
		})
	}
}
