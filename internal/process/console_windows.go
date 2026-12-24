package process

import (
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const oemCodePage = 1 // CP_OEMCP

func fromConsole(text []byte) string { return fromCodePage(oemCodePage, text) }

func fromCodePage(page uint32, text []byte) string {
	// One byte never becomes more than one UTF-16 unit in a console code page.
	wide := make([]uint16, len(text))
	n, err := windows.MultiByteToWideChar(page, 0, &text[0], int32(len(text)), &wide[0], int32(len(wide)))
	if err != nil {
		return "\uFFFD"
	}
	return string(utf16.Decode(wide[:n]))
}
