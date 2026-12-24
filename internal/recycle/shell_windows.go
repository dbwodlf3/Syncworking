//go:build windows

// Package recycle moves local project folders to the operating system's trash.
package recycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const Supported = true

const tsfDeleteRecycleIfPossible = 0x80

var (
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	createItem       = shell32.NewProc("SHCreateItemFromParsingName")
	knownFolderItem  = shell32.NewProc("SHGetKnownFolderItem")
	shellItemID      = windows.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	transferHandler  = windows.GUID{Data1: 0xd5e346a1, Data2: 0xf753, Data3: 0x4932, Data4: [8]byte{0xb4, 0x03, 0x45, 0x74, 0x80, 0x0e, 0x24, 0x98}}
	transferSourceID = windows.GUID{Data1: 0x00adb003, Data2: 0xbde9, Data3: 0x45c6, Data4: [8]byte{0x8e, 0x29, 0xd0, 0x9f, 0x93, 0x53, 0xe1, 0x08}}
)

// The first three slots in both shell interfaces are IUnknown.
type shellObject struct{ vtable *[16]uintptr }

func (p *shellObject) release() {
	syscall.SyscallN(p.vtable[2], uintptr(unsafe.Pointer(p)))
}

func shellError(hr uintptr) error {
	if int32(hr) >= 0 {
		return nil
	}
	switch uint32(hr) {
	case 0x80270002, 0x80270021, 0x80270022, 0x8027003F:
		return windows.ERROR_ACCESS_DENIED
	case 0x80270023:
		return windows.ERROR_PATH_NOT_FOUND
	case 0x80270027, 0x80270028, 0x80070020, 0x80070021:
		// RecycleItem can report a destination sharing violation for a locked source file.
		return errInUse
	case 0x80270036, 0x8027003A:
		return errors.New("이 위치의 Windows 휴지통을 사용할 수 없습니다")
	case 0x80270037:
		return errors.New("폴더가 휴지통 용량보다 큽니다. 휴지통 용량을 확인하세요")
	}
	if uint32(hr)>>16 == 0x8007 {
		return syscall.Errno(hr & 0xffff)
	}
	return fmt.Errorf("Windows Shell HRESULT 0x%08X", uint32(hr))
}

// ITransferSource::RecycleItem has no permanent-delete fallback. Obtain the
// transfer source from the item's parent and the destination from Windows.
func recycleOne(path string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	if err != nil && !errors.Is(err, syscall.Errno(1)) {
		return err
	} // S_FALSE is also initialized.
	defer windows.CoUninitialize()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var source, parent, transfer, bin, recycled *shellObject
	hr, _, _ := createItem.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&shellItemID)), uintptr(unsafe.Pointer(&source)))
	if err = shellError(hr); err != nil {
		return err
	}
	defer source.release()
	// IShellItem::GetParent, then IShellItem::BindToHandler(BHID_Transfer).
	hr, _, _ = syscall.SyscallN(source.vtable[4], uintptr(unsafe.Pointer(source)), uintptr(unsafe.Pointer(&parent)))
	if err = shellError(hr); err != nil {
		return err
	}
	defer parent.release()
	hr, _, _ = syscall.SyscallN(parent.vtable[3], uintptr(unsafe.Pointer(parent)), 0, uintptr(unsafe.Pointer(&transferHandler)), uintptr(unsafe.Pointer(&transferSourceID)), uintptr(unsafe.Pointer(&transfer)))
	if err = shellError(hr); err != nil {
		return err
	}
	defer transfer.release()
	hr, _, _ = knownFolderItem.Call(uintptr(unsafe.Pointer(windows.FOLDERID_RecycleBinFolder)), 0, 0, uintptr(unsafe.Pointer(&shellItemID)), uintptr(unsafe.Pointer(&bin)))
	if err = shellError(hr); err != nil {
		return err
	}
	defer bin.release()
	hr, _, _ = syscall.SyscallN(transfer.vtable[8], uintptr(unsafe.Pointer(transfer)), uintptr(unsafe.Pointer(source)), uintptr(unsafe.Pointer(bin)), tsfDeleteRecycleIfPossible, uintptr(unsafe.Pointer(&recycled)))
	if recycled != nil {
		defer recycled.release()
	}
	if err = shellError(hr); err != nil {
		return err
	}
	if recycled == nil {
		return errors.New("Windows did not return a Recycle Bin item")
	}
	return nil
}

// openMetadata follows links and mounted volumes unless the flags say otherwise.
func openMetadata(path string, flags uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|flags, 0)
}

func linkedDirectory(path string) (bool, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attr, err := windows.GetFileAttributes(name)
	return attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, err
}

// Each Syncworking-launched engine inherits a writable launcher.log handle.
// Excluding write sharing detects a live instance, including older releases.
func ProfileInUse(profile string) (bool, error) {
	name, err := windows.UTF16PtrFromString(filepath.Join(profile, "launcher.log"))
	if err != nil {
		return false, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return false, windows.CloseHandle(h)
}

// Identity tells a directory apart from any other one at the same path, now or
// later. On NTFS, it stays the same when the directory is moved or renamed on
// its drive. A link has none, nor has a directory that a volume is mounted at.
func Identity(path string) (string, error) {
	h, err := openMetadata(path, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return identityOf(h)
}

// TargetIdentity is the Identity of the directory that a path leads to, also
// through a link or into a mounted volume.
func TargetIdentity(path string) (string, error) {
	h, err := openMetadata(path, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return identityOf(h)
}

func identityOf(h windows.Handle) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", errors.New("일반 프로젝트 폴더를 선택하세요")
	}
	return fmt.Sprintf("%08x-%08x%08x-%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.HighDateTime, info.CreationTime.LowDateTime), nil
}

// Replaced reports whether a path certainly leads to another directory than the
// one with this identity. NTFS keeps the number of a directory for as long as it
// exists. On other file systems only a different volume proves it. Nothing does
// where Windows knows no volume, for example on a network share.
func Replaced(path, identity string) bool {
	h, err := openMetadata(path, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	volume, number := volumeAndNumber(identity)
	current, err := identityOf(h)
	currentVolume, currentNumber := volumeAndNumber(current)
	if err != nil || number == "" || volume == currentVolume && number == currentNumber {
		return false
	}
	const volumeNameGUID = 1
	var name, system [windows.MAX_PATH + 1]uint16
	if _, err := windows.GetFinalPathNameByHandle(h, &name[0], uint32(len(name)), volumeNameGUID); err != nil {
		return false
	}
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &system[0], uint32(len(system))); err != nil {
		return false
	}
	return volume != currentVolume || windows.UTF16ToString(system[:]) == "NTFS"
}

// volumeAndNumber leaves out the time of creation, which any program can set.
func volumeAndNumber(identity string) (volume, number string) {
	volume, number, _ = strings.Cut(identity, "-")
	number, _, _ = strings.Cut(number, "-")
	return volume, number
}

// FileProcessIdsUsingFileInformation is available for directories as well as
// files. This only queries holders and never changes another process's handles.
func pathUsers(path string) []string {
	h, err := openMetadata(path, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	var ios windows.IO_STATUS_BLOCK
	var buf [256]uintptr
	if err := windows.NtQueryInformationFile(h, &ios, (*byte)(unsafe.Pointer(&buf[0])), uint32(unsafe.Sizeof(buf)), 47); err != nil {
		return nil
	}
	count := *(*uint32)(unsafe.Pointer(&buf[0]))
	if count >= uint32(len(buf)) {
		return nil
	}
	var names []string
	for _, pid := range buf[1 : count+1] {
		if pid == uintptr(os.Getpid()) || pid == 0 {
			continue
		}
		proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			names = append(names, fmt.Sprintf("PID %d", pid))
			continue
		}
		var image [1024]uint16
		length := uint32(len(image))
		err = windows.QueryFullProcessImageName(proc, 0, &image[0], &length)
		windows.CloseHandle(proc)
		if err == nil {
			names = append(names, filepath.Base(windows.UTF16ToString(image[:length])))
		} else {
			names = append(names, fmt.Sprintf("PID %d", pid))
		}
	}
	return names
}
