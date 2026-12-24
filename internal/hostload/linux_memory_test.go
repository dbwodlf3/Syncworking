package hostload

import (
	"testing"
	"testing/fstest"
)

func TestLinuxMemoryWithinControlGroups(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  memory
	}{
		"host": {map[string]string{
			"proc/self/cgroup": "0::/user.slice/app.scope\n", "sys/fs/cgroup/user.slice/app.scope/memory.max": "max\n",
		}, memory{61440, 65536}},
		"container": {map[string]string{
			"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "2147483648\n", "sys/fs/cgroup/memory.current": "1073741824\n",
			"sys/fs/cgroup/memory.stat": "anon 536870912\ninactive_file 536870912\n",
		}, memory{1536, 2048}},
		"limited parent": {map[string]string{
			"proc/self/cgroup": "0::/jobs.slice/one.scope\n", "sys/fs/cgroup/jobs.slice/one.scope/memory.max": "max\n",
			"sys/fs/cgroup/jobs.slice/memory.max": "1073741824\n", "sys/fs/cgroup/jobs.slice/memory.current": "2147483648\n",
		}, memory{0, 1024}},
		"version 1 container": {map[string]string{
			"proc/self/cgroup":                            "5:cpu,cpuacct:/docker/one\n4:memory:/docker/one\n0::/\n",
			"sys/fs/cgroup/memory/memory.limit_in_bytes":  "2147483648\n",
			"sys/fs/cgroup/memory/memory.usage_in_bytes":  "1073741824\n",
			"sys/fs/cgroup/memory/memory.stat":            "inactive_file 1\ntotal_inactive_file 1073741824\n",
			"sys/fs/cgroup/cpu/memory.limit_in_bytes":     "1\n",
			"sys/fs/cgroup/memory/docker/two/memory.stat": "total_inactive_file 1\n",
		}, memory{2048, 2048}},
	} {
		system := fstest.MapFS{"proc/meminfo": {Data: []byte("MemTotal:       67108864 kB\nMemAvailable:   62914560 kB\n")}}
		for file, data := range tc.files {
			system[file] = &fstest.MapFile{Data: []byte(data)}
		}
		if got := linuxMemory(system); got != tc.want {
			t.Errorf("%s: %v MiB, want %v", name, got, tc.want)
		}
	}
	if linuxMemory(fstest.MapFS{}) != (memory{}) {
		t.Error("reported memory without a measurement")
	}
}
