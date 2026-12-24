package hostload

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

func readHost() (cpuTimes, memory) {
	var times cpuTimes
	if f, err := os.Open("/proc/stat"); err == nil {
		scan := bufio.NewScanner(f)
		if scan.Scan() {
			times = linuxCPUTimes(scan.Text())
		}
		f.Close()
	}
	return times, linuxMemory(os.DirFS("/"))
}

func linuxCPUTimes(line string) cpuTimes {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuTimes{}
	}
	var times cpuTimes
	// The final guest and guest_nice fields are already counted in user/nice.
	for i, field := range fields[1:min(len(fields), 9)] {
		ticks, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuTimes{}
		}
		times.total += ticks
		if i == 3 {
			times.idle = ticks
		}
	}
	return times
}
