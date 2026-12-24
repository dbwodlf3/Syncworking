package peerrun

import (
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// fromCodePage reads text that is not UTF-8. PowerShell and cmd have a UTF-8
// console here, so it comes from a program that does not ask the console and
// uses the ANSI code page. The console of bash has the OEM code page.
func fromCodePage(text []byte, shell string) string {
	var codePage uint32 // CP_ACP
	if shell == Bash {
		codePage = 1 // CP_OEMCP
	}
	// A byte never becomes more than one UTF-16 unit in such a code page.
	wide := make([]uint16, len(text))
	n, err := windows.MultiByteToWideChar(codePage, 0, &text[0], int32(len(text)), &wide[0], int32(len(wide)))
	if err != nil {
		return "\uFFFD"
	}
	return string(utf16.Decode(wide[:n]))
}
