//go:build !windows

package peerrun

import "strings"

func fromCodePage(text []byte, _ string) string {
	return strings.ToValidUTF8(string(text), "\uFFFD")
}
