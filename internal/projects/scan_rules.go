package projects

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// ScanExclusions compiles the subset of .stignore that allows a local walk
// to skip a directory before opening it. The caller visits parents first.
// Only Syncthing decides which files actually sync.
func ScanExclusions(rules []string) func(relative string) bool {
	exact, folded := newScanPatterns(), newScanPatterns()
	exact.root[".stfolder"], exact.root[".stversions"], exact.root[".stignore"] = true, true, true
	included := make(map[string]bool)
	for _, line := range rules {
		rule := strings.TrimSpace(strings.TrimPrefix(line, "\uFEFF"))
		if rule == "" || strings.HasPrefix(rule, "//") {
			continue
		}
		fold := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
		for strings.HasPrefix(rule, "(?d)") || strings.HasPrefix(rule, "(?i)") {
			fold = fold || strings.HasPrefix(rule, "(?i)")
			rule = rule[len("(?d)"):]
		}
		if strings.HasPrefix(rule, "#") {
			break
		}
		if exception, ok := strings.CutPrefix(rule, "!"); ok {
			// !/dist/source must keep dist open, but it cannot affect
			// /outputs. An unanchored exception could apply anywhere.
			root := literalRoot(exception)
			if root == "" {
				break
			}
			included[root] = true
			continue
		}
		if len(included) > 0 {
			if root := literalRoot(rule); root == "" || included[root] {
				continue
			}
		}
		rule = strings.TrimSuffix(rule, "{,~*}")
		if rule == "" || strings.ContainsAny(rule, `[]{}\()`) || strings.Contains(rule, "**") {
			continue
		}
		if fold {
			folded.add(strings.ToLower(rule))
		} else {
			exact.add(rule)
		}
	}
	return func(relative string) bool {
		relative = filepath.ToSlash(relative)
		return exact.matches(relative) || folded.used && folded.matches(strings.ToLower(relative))
	}
}

func literalRoot(pattern string) string {
	rest, rooted := strings.CutPrefix(pattern, "/")
	first, _, _ := strings.Cut(rest, "/")
	if !rooted || first == "." || first == ".." || strings.ContainsAny(first, `*?[]{}\()`) {
		return ""
	}
	// A case-insensitive exception can protect a case-sensitive pattern.
	return strings.ToLower(first)
}

type scanPatterns struct {
	used     bool
	names    map[string]bool
	root     map[string]bool
	patterns []string
	byDepth  map[int][]string
}

func newScanPatterns() scanPatterns {
	return scanPatterns{names: make(map[string]bool), root: make(map[string]bool), byDepth: make(map[int][]string)}
}

func (p *scanPatterns) add(rule string) {
	p.used = true
	name, rooted := strings.CutPrefix(rule, "/")
	switch {
	case !rooted && strings.Contains(name, "/"):
		// Unanchored multi-component rules are left to the engine.
	case rooted && strings.ContainsAny(name, "*?"):
		depth := strings.Count(name, "/")
		p.byDepth[depth] = append(p.byDepth[depth], name)
	case rooted:
		p.root[name] = true
	case strings.ContainsAny(name, "*?"):
		p.patterns = append(p.patterns, name)
	default:
		p.names[name] = true
	}
}

func (p *scanPatterns) matches(relative string) bool {
	name := path.Base(relative)
	if p.root[relative] || p.names[name] {
		return true
	}
	if len(p.byDepth) != 0 {
		for _, pattern := range p.byDepth[strings.Count(relative, "/")] {
			if match, _ := path.Match(pattern, relative); match {
				return true
			}
		}
	}
	for _, pattern := range p.patterns {
		if match, _ := path.Match(pattern, name); match {
			return true
		}
	}
	return false
}
