package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPrivateFileDoesNotInheritDirectoryAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identity")
	if err := CreatePrivate(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := CreatePrivate(path, []byte("second")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("competing creation: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "first" {
		t.Fatalf("original contents = %q, %v", got, err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("permissions can still be inherited: %v", err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		t.Fatalf("expected one access entry: %v", err)
	}
}
