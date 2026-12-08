//go:build !windows && !linux

package hostload

func readHost() (cpuTimes, *uint64) { return cpuTimes{}, nil }
