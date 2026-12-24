package process

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// ConsoleText converts the output of a console program to UTF-8. On Windows
// such programs write UTF-8 or the code page of the console, sometimes both.
func ConsoleText(output []byte) string {
	var text strings.Builder
	for line := range bytes.Lines(output) {
		if utf8.Valid(line) {
			text.Write(line)
		} else {
			text.WriteString(fromConsole(line))
		}
	}
	return text.String()
}
