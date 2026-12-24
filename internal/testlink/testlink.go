// Package testlink creates directory links for tests.
package testlink

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
)

// Directory creates a junction on Windows, which needs no privilege there, and
// a symbolic link elsewhere.
func Directory(t testing.TB, link, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	} else if output, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/j", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, output)
	}
}
