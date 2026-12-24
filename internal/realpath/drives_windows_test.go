package realpath

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/dbwodlf3/Syncworking/internal/testlink"
	"golang.org/x/sys/windows"
)

// useDrives replaces the drive letters that this process sees. Real mappings
// would appear in the whole Windows session.
func useDrives(t *testing.T, targets map[string]string) {
	t.Helper()
	const processDeviceMap, allAccess = 23, 0xF000F
	ntdll := windows.NewLazySystemDLL("ntdll.dll")
	call := func(name string, args ...uintptr) {
		t.Helper()
		if status, _, _ := ntdll.NewProc(name).Call(args...); status != 0 {
			t.Skipf("%s: %#x", name, status)
		}
	}
	attributes := windows.OBJECT_ATTRIBUTES{}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var drives, link windows.Handle
	call("NtCreateDirectoryObject", uintptr(unsafe.Pointer(&drives)), allAccess, uintptr(unsafe.Pointer(&attributes)))
	attributes.RootDirectory = drives
	for name, target := range targets {
		letter, err := windows.NewNTUnicodeString(name)
		if err != nil {
			t.Fatal(err)
		}
		destination, err := windows.NewNTUnicodeString(target)
		if err != nil {
			t.Fatal(err)
		}
		attributes.ObjectName = letter
		call("NtCreateSymbolicLinkObject", uintptr(unsafe.Pointer(&link)), allAccess, uintptr(unsafe.Pointer(&attributes)), uintptr(unsafe.Pointer(destination)))
	}
	call("NtSetInformationProcess", uintptr(windows.CurrentProcess()), processDeviceMap, uintptr(unsafe.Pointer(&drives)), unsafe.Sizeof(drives))
}

func TestMappedAndSubstitutedDrives(t *testing.T) {
	if os.Getenv("SYNCWORKING_TEST_DRIVES") != "1" {
		child := exec.Command(os.Args[0], "-test.run=^TestMappedAndSubstitutedDrives$", "-test.v")
		child.Env = append(os.Environ(), "SYNCWORKING_TEST_DRIVES=1")
		if output, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		return
	}
	base, err := Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(base, "Team", "Art")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	testlink.Directory(t, filepath.Join(base, "link"), filepath.Join(base, "Team"))
	system := filepath.VolumeName(base)
	share := `localhost\` + system[:1] + "$"
	useDrives(t, map[string]string{
		system: `\GLOBAL??\` + system,
		"UNC":  `\Device\Mup`,
		"S:":   `\??\` + base,
		"W:":   `\Device\LanmanRedirector\;W:0000000000000000\` + share + base[2:],
	})
	check := func(name, physical, kept string) {
		t.Helper()
		if resolved, err := Resolve(name); err != nil || resolved != physical {
			t.Errorf("Resolve(%q) = %q, %v", name, resolved, err)
		}
		if resolved, err := ResolveKeepingDrive(name); err != nil || resolved != kept {
			t.Errorf("ResolveKeepingDrive(%q) = %q, %v", name, resolved, err)
		}
	}
	check(`s:\team\ART`, folder, `S:\Team\Art`)
	check(`S:\link\Art`, folder, `S:\Team\Art`)
	check(`S:\`, base, `S:\`)
	if !Same(`S:\Team`, filepath.Dir(folder)) {
		t.Error("a substituted drive was not recognized")
	}
	if _, err := os.Stat(`W:\`); err != nil {
		t.Skipf("no access to this computer's own share: %v", err)
	}
	server := `\\` + share + folder[2:]
	check(`w:\team\ART`, server, `W:\Team\Art`)
	check(server, server, server)
	if !Same(`W:\Team\Art`, server) {
		t.Error("a mapped drive was not recognized")
	}
}
