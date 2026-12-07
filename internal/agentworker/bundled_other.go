//go:build !windows

package agentworker

import "path/filepath"

func nativeCandidates(dir, name string) []string { return []string{filepath.Join(dir, name)} }

func bundledCodex() string { return "" }
