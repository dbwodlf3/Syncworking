package hostload

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	getSystemTimes     = kernel32.NewProc("GetSystemTimes")
	globalMemoryStatus = kernel32.NewProc("GlobalMemoryStatusEx")
)

type memoryStatusEx struct {
	length, load                 uint32
	totalPhysical, availPhysical uint64
	totalPage, availPage         uint64
	totalVirtual, availVirtual   uint64
	availExtendedVirtual         uint64
}

func readHost() (cpuTimes, *uint64) {
	var times cpuTimes
	// GetSystemTimes covers only the calling processor group above 64 CPUs.
	if runtime.NumCPU() <= 64 {
		var idle, kernel, user windows.Filetime
		ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
		if ok != 0 {
			ticks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
			// Kernel time already includes idle time.
			times = cpuTimes{idle: ticks(idle), total: ticks(kernel) + ticks(user)}
		}
	}
	var memory memoryStatusEx
	memory.length = uint32(unsafe.Sizeof(memory))
	ok, _, _ := globalMemoryStatus.Call(uintptr(unsafe.Pointer(&memory)))
	if ok == 0 {
		return times, nil
	}
	mib := memory.availPhysical >> 20
	return times, &mib
}
