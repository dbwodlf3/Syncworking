//go:build !windows

package process

import "strings"

func fromConsole(text []byte) string { return strings.ToValidUTF8(string(text), "\uFFFD") }
