//go:build !windows

package agentsetup

import "strings"

func hookCommand(args []string) (string, error) {
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	return strings.Join(parts, " "), nil
}
