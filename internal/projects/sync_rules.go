package projects

import (
	"path"
	"runtime"
	"strings"
)

// ExcludingRule returns the rule of a folder's .stignore that keeps a file on
// this PC. The file does not have to exist yet. Syncthing applies the rules
// itself. This reads only plain names and wildcards within one name, so a file
// without a result can be excluded as well.
func ExcludingRule(rules, file string) string {
	return excludingRule(rules, file, runtime.GOOS == "windows" || runtime.GOOS == "darwin")
}

func excludingRule(rules, file string, anyCase bool) string {
	for rule := range strings.Lines(strings.TrimPrefix(rules, "\uFEFF")) {
		rule = strings.TrimSpace(rule)
		if rule == "" || strings.HasPrefix(rule, "//") {
			continue
		}
		if strings.HasPrefix(rule, "#") {
			return "" // It brings in other rules or changes how to read these.
		}
		pattern, name, shares, fold := rule, file, false, anyCase
		for {
			if rest, ok := strings.CutPrefix(pattern, "!"); ok {
				pattern, shares = rest, true
			} else if rest, ok := strings.CutPrefix(pattern, "(?i)"); ok {
				pattern, fold = rest, true
			} else if rest, ok := strings.CutPrefix(pattern, "(?d)"); ok {
				pattern = rest
			} else {
				break
			}
		}
		if fold {
			pattern, name = strings.ToLower(pattern), strings.ToLower(name)
		}
		// The first rule that matches decides.
		matches, understood := matchesRule(pattern, name)
		switch {
		case shares && (matches || !understood):
			return ""
		case matches:
			return rule
		}
	}
	return ""
}

// matchesRule applies a rule to a file and to the directories that contain it.
func matchesRule(pattern, file string) (matches, understood bool) {
	pattern, rooted := strings.CutPrefix(pattern, "/")
	if strings.ContainsAny(pattern, `{}\|`) || strings.Contains(pattern, "**") || strings.Contains(pattern, "[!") || strings.Contains(pattern, "[^") {
		return false, false
	}
	wanted, parts := strings.Split(pattern, "/"), strings.Split(file, "/")
	for start := 0; start+len(wanted) <= len(parts); start++ {
		matches := true
		for i, part := range wanted {
			same, err := path.Match(part, parts[start+i])
			if err != nil || part == "" {
				return false, false
			}
			matches = matches && same
		}
		if matches || rooted {
			return matches, true
		}
	}
	return false, true
}
