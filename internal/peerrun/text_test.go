package peerrun

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The parts in which output arrives do not change the text.
func TestDecodeInParts(t *testing.T) {
	text := "first\r\n한글 🙂 line\nprogress 1\rprogress 2\r" + strings.Repeat("긴 줄 ", 3000) + "\nno end é"
	for size := 1; size < 40; size++ {
		var d textDecoder
		var got strings.Builder
		for rest := []byte(text); len(rest) > 0; {
			n := min(size, len(rest))
			got.WriteString(d.lines(rest[:n]))
			if len(rest)%3 == 0 {
				got.WriteString(d.unfinished())
			}
			rest = rest[n:]
		}
		got.WriteString(d.all())
		if got.String() != text {
			t.Fatalf("changed the text in parts of %d bytes", size)
		}
	}
}

func TestDecodePromptAndInvalidText(t *testing.T) {
	var d textDecoder
	if got := d.lines([]byte("done\nContinue? \xed\x95")); got != "done\n" {
		t.Fatalf("%q", got)
	}
	if got := d.unfinished(); got != "Continue? " {
		t.Fatalf("prompt %q", got)
	}
	if got := d.lines([]byte("\x9c\n")); got != "한\n" && got != "\xed\x95\x9c\n" {
		t.Fatalf("%q", got)
	}
	d.lines([]byte("caf\xe9"))
	if got := d.unfinished(); got != "" && got != "caf" {
		t.Fatalf("guessed the encoding of an unfinished line: %q", got)
	}
	if got := d.lines([]byte(" ok\n")) + d.all(); !utf8.ValidString(got) {
		t.Fatalf("%q", got)
	}
}
