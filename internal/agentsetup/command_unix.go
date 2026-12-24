//go:build !windows

package agentsetup

import "strings"

func hookCommand(args []string) (string, error) { return earlierHookCommand(args), nil }

func earlierHookCommand(args []string) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	return strings.Join(parts, " ")
}
