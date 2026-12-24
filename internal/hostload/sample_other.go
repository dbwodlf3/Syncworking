//go:build !windows && !linux

package hostload

func readHost() (cpuTimes, memory) { return cpuTimes{}, memory{} }
