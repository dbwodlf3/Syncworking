//go:build !headless

package desktop

import (
	"runtime"
	"slices"
)

// Windows starts the app with this option when its user signs in.
const loginOption = "--windows-login"

// LoginLaunch tells such a start from one by a person.
func LoginLaunch(options []string) bool {
	return runtime.GOOS == "windows" && slices.Equal(options, []string{loginOption})
}
