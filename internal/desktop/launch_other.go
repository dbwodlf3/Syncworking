//go:build !windows && !headless

package desktop

import (
	"fmt"
	"os"
)

func AllowForeground() {}

func RemoveLoginStart() error { return nil }

func ReportStartupError(root string, err error) {
	fmt.Fprintln(os.Stderr, startupErrorText(root, err))
}
