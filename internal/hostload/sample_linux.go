package hostload

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

func readHost() (cpuTimes, *uint64) {
	var times cpuTimes
	if f, err := os.Open("/proc/stat"); err == nil {
		scan := bufio.NewScanner(f)
		if scan.Scan() {
			times = linuxCPUTimes(scan.Text())
		}
		f.Close()
	}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return times, nil
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) == 3 && fields[0] == "MemAvailable:" && fields[2] == "kB" {
			kib, err := strconv.ParseUint(fields[1], 10, 64)
			if err == nil {
				mib := kib >> 10
				return times, &mib
			}
			break
		}
	}
	return times, nil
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
