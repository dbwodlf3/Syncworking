package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// readFolder lists a shared folder. It leaves out links, which the engine does
// not follow on Windows, its temporary files, and what skip tells.
func readFolder(root string, skip func(relative string) bool) (listing folderListing, err error) {
	type directory struct {
		path  string
		entry *folderEntry
	}
	buffer := make([]uint64, 8<<10) // Aligned for the entries.
	listing.root = &folderEntry{directory: true}
	for unread := []directory{{".", listing.root}}; len(unread) > 0; {
		here := unread[len(unread)-1]
		unread = unread[:len(unread)-1]
		here.entry.entries = make(map[string]*folderEntry)
		err := listDirectory(filepath.Join(root, here.path), buffer, func(name string, e *directoryEntry) {
			relative := filepath.Join(here.path, name)
			switch {
			case name == "." || name == "..":
				return
			case e.attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 &&
				(e.reparseTag == windows.IO_REPARSE_TAG_SYMLINK || e.reparseTag == windows.IO_REPARSE_TAG_MOUNT_POINT):
				return
			case strings.HasPrefix(name, "~syncthing~") && strings.HasSuffix(name, ".tmp"), skip(relative):
				return
			}
			entry := &folderEntry{size: e.size, written: fileTime(e.writeTime), created: e.creationTime, changed: e.changeTime}
			here.entry.entries[name] = entry
			listing.count++
			if entry.directory = e.attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0; entry.directory {
				unread = append(unread, directory{relative, entry})
			}
		})
		// Another program can remove a directory at any time, and the engine has
		// no more rights than this process.
		if err != nil && (here.entry == listing.root || !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrPermission)) {
			return listing, err
		}
	}
	return listing, nil
}

// fileInUse tells whether a program keeps others from replacing a file.
func fileInUse(path string) bool {
	// Only the functions of Go do this for a long path themselves.
	if network, ok := strings.CutPrefix(path, `\\`); ok {
		path = `\\?\UNC\` + network
	} else {
		path = `\\?\` + path
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	// A running program can be renamed but not written.
	file, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err == nil {
		windows.CloseHandle(file)
	}
	return err == windows.ERROR_SHARING_VIOLATION
}

func fileTime(ticks int64) time.Time {
	t := windows.Filetime{LowDateTime: uint32(ticks), HighDateTime: uint32(ticks >> 32)}
	return time.Unix(0, t.Nanoseconds())
}

// directoryEntry is the fixed part of FILE_FULL_DIR_INFO.
type directoryEntry struct {
	next, index                                     uint32
	creationTime, accessTime, writeTime, changeTime int64
	size, allocated                                 int64
	attributes, nameLength                          uint32
	reparseTag                                      uint32 // Or the size of extended attributes.
}

func listDirectory(path string, buffer []uint64, entry func(name string, e *directoryEntry)) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	for {
		err := windows.GetFileInformationByHandleEx(windows.Handle(directory.Fd()), windows.FileFullDirectoryInfo,
			(*byte)(unsafe.Pointer(&buffer[0])), uint32(len(buffer)*8))
		if err == windows.ERROR_NO_MORE_FILES {
			return nil
		}
		if err != nil {
			return err
		}
		for e := (*directoryEntry)(unsafe.Pointer(&buffer[0])); ; e = (*directoryEntry)(unsafe.Add(unsafe.Pointer(e), e.next)) {
			const nameOffset = 68
			entry(windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Add(unsafe.Pointer(e), nameOffset)), e.nameLength/2)), e)
			if e.next == 0 {
				break
			}
		}
	}
}
