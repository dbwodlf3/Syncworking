//go:build !windows

package atomicfile

// CreatePrivate uses the 0600 permissions already set by os.CreateTemp.
func CreatePrivate(filename string, data []byte) error {
	return Create(filename, data)
}
