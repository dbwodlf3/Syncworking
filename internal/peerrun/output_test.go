package peerrun

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOutputKeepsTheEnd(t *testing.T) {
	o := NewOutput(1000)
	var all strings.Builder
	for i := range 2000 {
		line := fmt.Sprintf("%d 번째 줄\n", i)
		o.Append(line)
		all.WriteString(line)
		if len(o.kept) > 1250+len(line) {
			t.Fatalf("keeps %d bytes", len(o.kept))
		}
	}
	text := all.String()
	if o.Size() != int64(len(text)) {
		t.Fatalf("size %d, want %d", o.Size(), len(text))
	}
	for limit := 1; limit < 60; limit++ {
		tail, start := o.Tail(limit)
		if len(tail) > limit || !utf8.ValidString(tail) || !strings.HasSuffix(text, tail) || start != int64(len(text)-len(tail)) || limit > 2 && len(tail) < limit-2 {
			t.Fatalf("last %d bytes: %q from %d", limit, tail, start)
		}
	}
	// Reading on from offset to offset gives the rest of the text once.
	first, offset := o.From(0, 100)
	if offset == 0 || !strings.Contains(text, first) {
		t.Fatalf("%q from %d", first, offset)
	}
	begin := offset
	var rest strings.Builder
	for offset < o.Size() {
		part, start := o.From(offset, 100)
		if start != offset || part == "" || !utf8.ValidString(part) {
			t.Fatalf("part %q starts at %d, want %d", part, start, offset)
		}
		rest.WriteString(part)
		offset = start + int64(len(part))
	}
	if rest.String() != text[begin:] {
		t.Fatal("reading in parts changed the text")
	}
	if part, start := o.From(o.Size()+5, 100); part != "" || start != o.Size() {
		t.Fatalf("%q from %d after the end", part, start)
	}
}
