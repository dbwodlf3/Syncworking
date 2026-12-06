package recycle

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

// Opt in on a Windows desktop to exercise the real Recycle Bin with test data.
func TestWindowsRecycleBin(t *testing.T) {
	if os.Getenv("SYNCWORKING_TEST_RECYCLEBIN") != "1" {
		t.Skip("requires an interactive Windows Recycle Bin")
	}
	dir := filepath.Join(t.TempDir(), "Syncworking-recycle-test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("recycle smoke test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := recycleOne(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("original path after recycle: %v", err)
	}
}

// A separate process owns the handle as an editor or directory watcher would.
func TestRecycleHandleHelper(t *testing.T) {
	path := os.Getenv("SYNCWORKING_RECYCLE_TEST_HANDLE")
	if path == "" {
		t.Skip("child process for the Recycle Bin tests")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	access, sharing := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if info.IsDir() {
		access = windows.FILE_LIST_DIRECTORY
		sharing |= windows.FILE_SHARE_DELETE
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, access, sharing, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	os.Stdout.WriteString("ready\n")
	bufio.NewReader(os.Stdin).ReadByte()
}

func holdTestPath(t *testing.T, path string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRecycleHandleHelper$")
	cmd.Env = append(os.Environ(), "SYNCWORKING_RECYCLE_TEST_HANDLE="+path)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() {
		input.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(release)
	if s, err := bufio.NewReader(output).ReadString('\n'); err != nil || s != "ready\n" {
		t.Fatalf("watcher %q %v", s, err)
	}
	return release
}

func TestWindowsRecycleWithDirectoryWatcher(t *testing.T) {
	if os.Getenv("SYNCWORKING_TEST_RECYCLEBIN") != "1" {
		t.Skip("requires an interactive Windows Recycle Bin")
	}
	root := filepath.Join(t.TempDir(), "Syncworking-watched-recycle-test")
	folder := filepath.Join(root, ".git", "refs")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "sample.txt"), []byte("keep in trash"), 0600); err != nil {
		t.Fatal(err)
	}
	holdTestPath(t, folder)
	id, err := Identity(root)
	if err != nil {
		t.Fatal(err)
	}
	r := Move(root, id)
	if r.BlockedPath != "" || r.Moved < 2 {
		t.Fatalf("watched move %+v", r)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("original still present: %v", err)
	}
}

func TestWindowsRecycleReportsLockedFileAndRetries(t *testing.T) {
	if os.Getenv("SYNCWORKING_TEST_RECYCLEBIN") != "1" {
		t.Skip("requires an interactive Windows Recycle Bin")
	}
	root := filepath.Join(t.TempDir(), "Syncworking-locked-file-test")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(root, "open.txt")
	if err := os.WriteFile(locked, []byte("still open"), 0600); err != nil {
		t.Fatal(err)
	}
	release := holdTestPath(t, locked)
	id, err := Identity(root)
	if err != nil {
		t.Fatal(err)
	}
	if r := Move(root, id); r.BlockedPath != locked || r.Moved != 0 || !slices.Contains(r.Apps, filepath.Base(os.Args[0])) {
		t.Fatalf("locked file result %+v", r)
	}
	release()
	if r := Move(root, id); r.BlockedPath != "" || r.Moved != 1 {
		t.Fatalf("retry result %+v", r)
	}
}
