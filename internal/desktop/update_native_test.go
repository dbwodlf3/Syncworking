//go:build !headless

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestNativeStartupRestoresBeforeWindowOpens(t *testing.T) {
	d := &Desktop{library: t.TempDir(), lastProjectPath: filepath.Join(t.TempDir(), "last-project.json"), releaseVersion: "v1.2.3"}
	if err := atomicfile.WriteJSON(d.updateProjectsPath(), updateProjects{Version: d.releaseVersion}); err != nil {
		t.Fatal(err)
	}
	window := &WindowService{Desktop: d, startup: make(chan startupProjectsResult, 1)}
	if err := window.ServiceStartup(t.Context(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(d.updateProjectsPath()); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup waited for the webview to request project restoration")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := window.RestoreStartupProjects(); err != nil {
		t.Fatal(err)
	}
}
