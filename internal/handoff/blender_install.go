package handoff

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/dbwodlf3/Syncworking/internal/process"
)

// Discover vendor installations independently of the agent's working directory
// and PATH. On Windows Blender installs each release in Blender <major>.<minor>.
func installedBlender(shares []string) string {
	var name string
	switch runtime.GOOS {
	case "windows":
		var best []int
		for _, variable := range []string{"ProgramW6432", "ProgramFiles"} {
			base := os.Getenv(variable)
			if !filepath.IsAbs(base) {
				continue
			}
			root := filepath.Join(base, "Blender Foundation")
			dirs, _ := os.ReadDir(root)
			for _, dir := range dirs {
				var major, minor int
				if _, err := fmt.Sscanf(dir.Name(), "Blender %d.%d", &major, &minor); err != nil || !dir.IsDir() ||
					major < 1 || minor < 0 || dir.Name() != fmt.Sprintf("Blender %d.%d", major, minor) {
					continue
				}
				version := []int{major, minor}
				if slices.Compare(version, best) > 0 {
					if exe, ok := process.LocalFile(filepath.Join(root, dir.Name(), "blender.exe"), shares); ok {
						name, best = exe, version
					}
				}
			}
		}
		return name
	case "darwin":
		name = "/Applications/Blender.app/Contents/MacOS/Blender"
	case "linux":
		name = "/usr/bin/blender"
	default:
		return ""
	}
	exe, _ := process.LocalFile(name, shares)
	return exe
}
