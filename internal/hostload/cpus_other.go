//go:build !windows

package hostload

import "runtime"

// LogicalCPUs counts the processors of this PC.
func LogicalCPUs() int { return runtime.NumCPU() }
