package agentsetup

import (
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/sys/windows"
)

// Characters that PowerShell or cmd replaces even between double quotes.
const expanded = "%!$`\"“”„\r\n"

// hookCommand spells a command for both shells in which Codex runs hooks on
// Windows: PowerShell, or cmd where Codex has no shell set. PowerShell takes a
// quoted program name for a text, so the name goes without quotes.
func hookCommand(args []string) (string, error) {
	parts := make([]string, len(args))
	for i, arg := range args {
		fits := func(s string) bool { return !strings.ContainsAny(s, expanded) }
		if i == 0 {
			fits = needsNoQuotes
		}
		if !fits(arg) {
			if arg = shorten(arg, fits); !fits(arg) {
				return powerShellCommand(args)
			}
		}
		if i > 0 {
			arg = `"` + arg + `"`
		}
		parts[i] = arg
	}
	return strings.Join(parts, " "), nil
}

func needsNoQuotes(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(`\:._-~`, r)
	})
}

// shorten replaces only the names in a path that do not fit, so that a person
// who reviews the hook still recognizes the program.
func shorten(path string, fits func(string) bool) string {
	volume := filepath.VolumeName(path)
	names := strings.Split(path[len(volume):], "\\")
	for i, name := range names {
		if name != "" && !fits(name) {
			names[i] = filepath.Base(shortAlias(volume + strings.Join(names[:i+1], "\\")))
		}
	}
	return volume + strings.Join(names, "\\")
}

// shortAlias returns the path with 8.3 names. Many volumes have none, and the
// result is the same path again.
func shortAlias(path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		return path
	}
	return windows.UTF16ToString(buf[:n])
}

// powerShellCommand is for paths that no spelling brings through both shells.
func powerShellCommand(args []string) (string, error) {
	parts := make([]string, len(args))
	for i, arg := range args {
		if strings.ContainsAny(arg, "\"\r\n") {
			return "", ErrCommandPath
		}
		for _, quote := range "'‘’‚‛" {
			arg = strings.ReplaceAll(arg, string(quote), string([]rune{quote, quote}))
		}
		parts[i] = "'" + arg + "'"
	}
	return "& " + strings.Join(parts, " "), nil
}

// earlierHookCommand is what earlier releases wrote. Only cmd runs it.
func earlierHookCommand(args []string) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		if strings.ContainsAny(arg, "%!") {
			arg = shortAlias(arg)
		}
		parts[i] = `"` + arg + `"`
	}
	return strings.Join(parts, " ")
}
