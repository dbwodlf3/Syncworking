package desktop

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// setTimes makes a file or directory look as if nobody has touched it since.
func setTimes(t *testing.T, path string, last time.Time) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := windows.CreateFile(name, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(file)
	filetime := windows.NsecToFiletime(last.UnixNano())
	ticks := int64(filetime.HighDateTime)<<32 | int64(filetime.LowDateTime)
	info := struct { // FILE_BASIC_INFO. Zero keeps the attributes.
		created, accessed, written, changed int64
		attributes                          uint32
	}{ticks, ticks, ticks, ticks, 0}
	if err := windows.SetFileInformationByHandle(file, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatal(err)
	}
}

func TestReadFolder(t *testing.T) {
	pc, elsewhere := syncedPC{directory: t.TempDir()}, syncedPC{directory: t.TempDir()}
	for i := range 1000 { // More than Windows returns at once.
		pc.write(t, fmt.Sprintf("many/%s %d.txt", strings.Repeat("long name", 7), i), "text")
	}
	pc.write(t, "src/main.go", "package main")
	pc.write(t, "src/~syncthing~main.go.tmp", "half of a new version")
	pc.write(t, "src/node_modules/library/index.js", "library")
	pc.write(t, "Cafe\u0301/menu.txt", "menu")
	elsewhere.write(t, "outside.txt", "outside")
	if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", filepath.Join(pc.directory, "link"), elsewhere.directory).CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	source := filepath.Join(pc.directory, "src", "main.go")
	written := time.Date(2020, 1, 2, 3, 4, 5, 678900, time.Local)
	setTimes(t, source, written) // Moving it sets a later time of its last change.
	read := func() folderListing {
		t.Helper()
		listing, err := readFolder(pc.directory, func(name string) bool { return name == filepath.Join("src", "node_modules") })
		if err != nil {
			t.Fatal(err)
		}
		return listing
	}
	listing := read()
	if names := slices.Sorted(maps.Keys(listing.root.entries)); !slices.Equal(names, []string{"Cafe\u0301", "many", "src"}) {
		t.Fatalf("%q", names)
	}
	src := listing.root.entries["src"]
	file := src.entries["main.go"]
	if len(src.entries) != 1 || file == nil || file.directory || file.size != 12 || !file.written.Equal(written) || file.created == 0 || file.changed == 0 {
		t.Fatalf("%+v, %+v", src, file)
	}
	if n := len(listing.root.entries["many"].entries); n != 1000 || listing.count != 1005 {
		t.Fatalf("%d of 1000 files in one directory, %d in all", n, listing.count)
	}

	if err := os.Rename(source, source+"x"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(source+"x", source); err != nil {
		t.Fatal(err)
	}
	if again := read().root.entries["src"].entries["main.go"]; again.digest() == file.digest() || !again.written.Equal(written) {
		t.Errorf("a file that was moved away and back: %+v, before %+v", again, file)
	}
	if _, err := readFolder(filepath.Join(pc.directory, "missing"), func(string) bool { return false }); err == nil {
		t.Error("read a folder that does not exist")
	}
}
