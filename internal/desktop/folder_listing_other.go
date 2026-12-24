//go:build !windows

package desktop

import "errors"

func readFolder(string, func(string) bool) (folderListing, error) {
	return folderListing{}, errors.ErrUnsupported
}

func fileInUse(string) bool { return false }
