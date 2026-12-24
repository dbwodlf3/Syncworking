package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

// Windows refuses to open the directory of the Store apps. Their programs still
// open and run by full path.
func TestLocalFileInsideUnopenableDirectory(t *testing.T) {
	dropBackupPrivileges(t)
	base, err := realpath.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, shared := filepath.Join(base, "store"), filepath.Join(base, "shared")
	program := filepath.Join(store, "package", "agent.exe")
	for _, file := range []string{program, filepath.Join(shared, "package", "agent.exe")} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	testlink.Directory(t, filepath.Join(store, "link"), filepath.Join(shared, "package"))
	const everyone = "*S-1-1-0"
	if output, err := exec.Command("icacls.exe", store, "/deny", everyone+":(S)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v %s", err, output)
	}
	t.Cleanup(func() {
		if output, err := exec.Command("icacls.exe", store, "/remove:d", everyone).CombinedOutput(); err != nil {
			t.Errorf("icacls: %v %s", err, output)
		}
	})
	if _, err := realpath.Resolve(store); err == nil {
		t.Fatal("the directory opens regardless of its permissions")
	}
	for _, test := range []struct {
		name, folder string
		accepted     bool
	}{
		{program, shared, true},
		{program, store, false},
		{program, filepath.Join(store, "package"), false},
		{program, base, false},
		{filepath.Join(store, "link", "agent.exe"), shared, false},
		// The location of the link itself stays unknown.
		{filepath.Join(store, "link", "agent.exe"), filepath.Join(base, "elsewhere"), false},
		{filepath.Join(store, "package", "missing.exe"), shared, false},
	} {
		if name, ok := LocalFile(test.name, []string{test.folder}); ok != test.accepted || (ok && name != test.name) {
			t.Errorf("%s with %s shared: %q, %v", test.name, test.folder, name, ok)
		}
	}
}

// An elevated process can hold privileges that open every directory. The test
// needs the view of an ordinary one.
func dropBackupPrivileges(t *testing.T) {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	for _, name := range []string{"SeBackupPrivilege", "SeRestorePrivilege"} {
		off := windows.Tokenprivileges{PrivilegeCount: 1} // Without attributes the privilege is disabled.
		if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &off.Privileges[0].Luid); err != nil {
			t.Fatal(err)
		}
		if err := windows.AdjustTokenPrivileges(token, false, &off, 0, nil, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
