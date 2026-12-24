package hostload

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestGroupTimes(t *testing.T) {
	getSystemTimes := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemTimes")
	system := func() cpuTimes {
		var idle, kernel, user windows.Filetime
		if ok, _, err := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok == 0 {
			t.Fatal(err)
		}
		ticks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
		return cpuTimes{idle: ticks(idle), total: ticks(kernel) + ticks(user)}
	}
	before := system()
	got, ok := groupTimes(0)
	after := system()
	if !ok || LogicalCPUs() <= 64 && (got.idle < before.idle || got.idle > after.idle || got.total < before.total || got.total > after.total) {
		t.Errorf("%+v, want between %+v and %+v", got, before, after)
	}
	if _, ok := groupTimes(1000); ok {
		t.Error("has measured a group that does not exist")
	}
}
