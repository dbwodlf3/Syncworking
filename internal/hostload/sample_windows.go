package hostload

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	globalMemoryStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	querySystem        = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQuerySystemInformationEx")
)

type memoryStatusEx struct {
	length, load                 uint32
	totalPhysical, availPhysical uint64
	totalPage, availPage         uint64
	totalVirtual, availVirtual   uint64
	availExtendedVirtual         uint64
}

// LogicalCPUs counts the processors of this PC. Go sees one processor group,
// which has up to 64 of them.
func LogicalCPUs() int {
	return int(windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS))
}

func readHost() (cpuTimes, memory) {
	var times cpuTimes
	for group := uint16(0); windows.GetActiveProcessorCount(group) > 0; group++ {
		part, ok := groupTimes(group)
		if !ok {
			times = cpuTimes{}
			break
		}
		times.idle += part.idle
		times.total += part.total
	}
	var status memoryStatusEx
	status.length = uint32(unsafe.Sizeof(status))
	ok, _, _ := globalMemoryStatus.Call(uintptr(unsafe.Pointer(&status)))
	if ok == 0 {
		return times, memory{}
	}
	// Windows refuses more memory when its page file is used up, even if some
	// physical memory is free.
	return times, memory{min(status.availPhysical, status.availPage) >> 20, status.totalPhysical >> 20}
}

// groupTimes adds up the times of the processors in a group. GetSystemTimes
// tells the same, but only about one group.
func groupTimes(group uint16) (times cpuTimes, ok bool) {
	var processors [64]struct {
		idle, kernel, user, dpc, interrupt uint64
		interrupts, _                      uint32
	}
	var size uint32
	status, _, _ := querySystem.Call(windows.SystemProcessorPerformanceInformation, uintptr(unsafe.Pointer(&group)), unsafe.Sizeof(group),
		uintptr(unsafe.Pointer(&processors)), unsafe.Sizeof(processors), uintptr(unsafe.Pointer(&size)))
	if status != 0 {
		return cpuTimes{}, false
	}
	for _, p := range processors {
		times.idle += p.idle
		times.total += p.kernel + p.user // Kernel time already includes idle time.
	}
	return times, true
}
