package agentsetup

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func hookCommand(args []string) (string, error) {
	parts := make([]string, len(args))
	for i, arg := range args {
		if strings.ContainsAny(arg, "%!") && filepath.IsAbs(arg) {
			// cmd expands environment references even inside quotes. Use the
			// existing file's short alias if it provides a literal spelling.
			p, err := windows.UTF16PtrFromString(arg)
			if err != nil {
				return "", ErrCommandPath
			}
			buf := make([]uint16, 32768)
			n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
			if err != nil || n == 0 || n >= uint32(len(buf)) {
				return "", ErrCommandPath
			}
			arg = windows.UTF16ToString(buf[:n])
		}
		if strings.ContainsAny(arg, "%!\"\r\n") {
			return "", ErrCommandPath
		}
		parts[i] = "\"" + arg + "\""
	}
	return strings.Join(parts, " "), nil
}
