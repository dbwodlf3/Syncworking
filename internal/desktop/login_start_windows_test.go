//go:build !headless

package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"

	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// useOwnUserKey keeps the settings of the person at this PC out of the test. Until
// it ends, this process sees an empty file in their place.
func useOwnUserKey(t *testing.T) {
	t.Helper()
	api := windows.NewLazySystemDLL("advapi32.dll")
	call := func(name string, args ...uintptr) {
		t.Helper()
		if code, _, _ := api.NewProc(name).Call(args...); code != 0 {
			t.Fatalf("%s: %v", name, syscall.Errno(code))
		}
	}
	file, err := windows.UTF16PtrFromString(filepath.Join(t.TempDir(), "user.dat"))
	if err != nil {
		t.Fatal(err)
	}
	var key registry.Key
	call("RegLoadAppKeyW", uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(&key)), registry.ALL_ACCESS, 0, 0)
	t.Cleanup(func() { key.Close() })
	current := int32(-0x7fffffff) // This call knows the key only by its 64-bit form.
	call("RegOverridePredefKey", uintptr(current), uintptr(key))
	t.Cleanup(func() { call("RegOverridePredefKey", uintptr(current), 0) })
}

func TestStartWithWindows(t *testing.T) {
	useOwnUserKey(t)
	window := &WindowService{}
	set := func(on bool) {
		t.Helper()
		if err := window.SetLoginStart(on); err != nil {
			t.Fatal(err)
		}
	}
	want := func(on bool) {
		t.Helper()
		if got, err := window.LoginStart(); err != nil || got != on {
			t.Fatalf("starts with Windows: %t, %v, want %t", got, err, on)
		}
	}
	names := func(path string) []string {
		t.Helper()
		key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		names, err := key.ReadValueNames(0)
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	write := func(path string, store func(registry.Key) error) {
		t.Helper()
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		if err := store(key); err != nil {
			t.Fatal(err)
		}
	}
	switchInWindows := func(state byte) {
		t.Helper()
		write(loginSwitches, func(key registry.Key) error {
			return key.SetBinaryValue(loginName, []byte{state, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8})
		})
	}

	want(false)
	set(false)
	set(true)
	want(true)
	command, err := loginValue(loginStarts, registry.Key.GetStringValue)
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	line, lineErr := windows.DecomposeCommandLine(command)
	if err := errors.Join(err, lineErr); err != nil || !realpath.Same(line[0], program) || !LoginLaunch(line[1:]) {
		t.Fatalf("Windows starts %q, %v", command, err)
	}
	if LoginLaunch(nil) || LoginLaunch([]string{"--install-moonlight=1"}) {
		t.Fatal("a launch by a person counts as one by Windows")
	}

	switchInWindows(3)
	want(false)
	switchInWindows(2)
	want(true)
	switchInWindows(1)
	want(false)
	set(true) // The person has changed their mind in the app.
	want(true)

	write(loginStarts, func(key registry.Key) error { return key.SetStringValue("Another program", "another.exe") })
	switchInWindows(2)
	if err := RemoveLoginStart(); err != nil {
		t.Fatal(err)
	}
	if starts, switches := names(loginStarts), names(loginSwitches); len(starts) != 1 || starts[0] != "Another program" || len(switches) != 0 {
		t.Fatalf("left after the app was removed: %v, %v", starts, switches)
	}
	want(false)

	other := `"C:\Another copy\Syncworking.exe" ` + loginOption
	write(loginStarts, func(key registry.Key) error { return key.SetStringValue(loginName, other) })
	want(false)
	set(false)
	if kept, err := loginValue(loginStarts, registry.Key.GetStringValue); err != nil || kept != other {
		t.Fatalf("changed the entry of another copy: %q, %v", kept, err)
	}
	set(true)
	want(true)

	write(loginStarts, func(key registry.Key) error { return key.SetDWordValue(loginName, 1) })
	if _, err := window.LoginStart(); err != errLoginStart {
		t.Fatalf("an entry that nobody can read: %v", err)
	}
	set(true)
	want(true)
}
