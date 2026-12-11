//go:build !windows && !linux

package atomicfile

import "os"

func publishNew(from, to string) error {
	return os.Link(from, to)
}
