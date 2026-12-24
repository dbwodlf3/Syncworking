package peerrun

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// A longer line without an end is passed on in parts.
const maxLine = 4 << 10

// textDecoder turns the output of a command into UTF-8. Some Windows programs
// write in a code page of the PC, also next to others in the same run, so each
// line is decided on its own.
type textDecoder struct {
	shell string
	rest  []byte
}

// lines returns the text up to the last end of a line and keeps the rest.
func (d *textDecoder) lines(output []byte) string {
	d.rest = append(d.rest, output...)
	end := bytes.LastIndexAny(d.rest, "\r\n") + 1
	if end == 0 && len(d.rest) > maxLine {
		end = len(d.rest) - incomplete(d.rest)
	}
	return d.take(end)
}

// unfinished returns the start of a line, such as a prompt, as far as it is
// certain how to read it.
func (d *textDecoder) unfinished() string {
	end := len(d.rest) - incomplete(d.rest)
	if !utf8.Valid(d.rest[:end]) {
		return ""
	}
	return d.take(end)
}

// all returns what is left when the output has ended.
func (d *textDecoder) all() string { return d.take(len(d.rest)) }

func (d *textDecoder) take(n int) string {
	var text strings.Builder
	for line := range bytes.Lines(d.rest[:n]) {
		if utf8.Valid(line) {
			text.Write(line)
		} else {
			text.WriteString(fromCodePage(line, d.shell))
		}
	}
	d.rest = append(d.rest[:0], d.rest[n:]...)
	return text.String()
}

// incomplete counts the bytes of a UTF-8 character at the end that is cut off.
func incomplete(text []byte) int {
	for n := 1; n < utf8.UTFMax && n <= len(text); n++ {
		if start := text[len(text)-n:]; utf8.RuneStart(start[0]) {
			if utf8.FullRune(start) {
				return 0
			}
			return n
		}
	}
	return 0
}
