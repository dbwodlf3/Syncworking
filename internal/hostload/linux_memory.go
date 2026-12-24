package hostload

import (
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
)

// linuxMemory reads the memory of this PC. A container finds the memory of
// its host in meminfo, so the limits of its control groups count as well.
func linuxMemory(system fs.FS) memory {
	free, ok := number(system, "proc/meminfo", "MemAvailable:")
	if !ok {
		return memory{}
	}
	total, _ := number(system, "proc/meminfo", "MemTotal:")
	free, total = free<<10, total<<10
	groups, _ := fs.ReadFile(system, "proc/self/cgroup")
	for line := range strings.Lines(string(groups)) {
		_, group, _ := strings.Cut(strings.TrimSpace(line), ":")
		controllers, dir, _ := strings.Cut(group, ":")
		mount, limit, usage, cache := "sys/fs/cgroup", "memory.max", "memory.current", "inactive_file "
		if controllers != "" { // Version 1 has a hierarchy for each controller.
			if !slices.Contains(strings.Split(controllers, ","), "memory") {
				continue
			}
			mount, limit, usage, cache = mount+"/memory", "memory.limit_in_bytes", "memory.usage_in_bytes", "total_inactive_file "
		}
		// Each group up to the top can have a limit. In a container the top is
		// often its own group.
		for dir = path.Join(mount, dir); strings.HasPrefix(dir, mount); dir = path.Dir(dir) {
			if most, limited := number(system, path.Join(dir, limit), ""); limited {
				used, _ := number(system, path.Join(dir, usage), "")
				reclaimable, _ := number(system, path.Join(dir, "memory.stat"), cache)
				used -= min(used, reclaimable)
				free, total = min(free, most-min(most, used)), min(total, most)
			}
		}
	}
	return memory{free >> 20, total >> 20}
}

// number reads the value after a name, or the only value of a file.
func number(system fs.FS, file, name string) (uint64, bool) {
	data, _ := fs.ReadFile(system, file)
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(line, name); ok {
			value, _, _ = strings.Cut(strings.TrimSpace(value), " ")
			n, err := strconv.ParseUint(value, 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}
