package diff

import (
	"bytes"
	"strings"
	"testing"
)

func TestConflictComparisonIdenticalText(t *testing.T) {
	data := []byte{0xff, 0xfe, 'a', 0, '\r', 0, '\n', 0}
	original, err := Read(bytes.NewReader(data))
	if err != nil || original.Mode != "text" || original.Text != "a\r\n" {
		t.Fatalf("UTF-16 preview = %+v, %v", original, err)
	}
	if got := Compare(original, Preview{Mode: "text", Text: "a\n"}); got.Mode != "same" {
		t.Fatalf("line endings changed the comparison: %+v", got)
	}
	binary, err := Read(bytes.NewReader([]byte{0, 1, 2}))
	if err != nil || Compare(original, binary).Mode != "binary" {
		t.Fatalf("binary preview = %+v, %v", binary, err)
	}
}

func TestConflictComparisonRejectsLossyUTF16(t *testing.T) {
	for _, data := range [][]byte{
		{0xff, 0xfe, 0x00, 0xd8},             // high surrogate without its pair
		{0xff, 0xfe, 0x01, 0xd8, 'x', 0},     // high surrogate followed by ASCII
		{0xfe, 0xff, 0xdc, 0x01, 0xd8, 0x00}, // reversed pair
		{0xfe, 0xff, 0, 0},
		{0xff, 0xfe, 'x'},
	} {
		if got := FromBytes(data); got.Mode != "binary" {
			t.Fatalf("decoded malformed or binary input %x as %+v", data, got)
		}
	}
	for _, data := range [][]byte{
		{0xfe, 0xff, 0xd8, 0x3d, 0xde, 0x00, 0xff, 0xfd},
		{0xff, 0xfe, 0x3d, 0xd8, 0x00, 0xde, 0xfd, 0xff},
	} {
		if got := FromBytes(data); got.Mode != "text" || got.Text != "\U0001f600\ufffd" {
			t.Fatalf("lost valid UTF-16 text: %+v", got)
		}
	}
}

func TestConflictComparisonRepeatedContextAtLineLimit(t *testing.T) {
	const changedLine = 800
	prefix := strings.Repeat("row\n", changedLine-1)
	suffix := strings.Repeat("row\n", maxLines-changedLine)
	left, right := prefix+"before\n"+suffix, prefix+"after\n"+suffix
	got := compareText(left, right)
	if got.Mode != "diff" || len(got.Hunks) != 1 || len(got.Hunks[0]) != 8 {
		t.Fatalf("one edit should have three context lines on either side, got mode %q and %d hunks", got.Mode, len(got.Hunks))
	}
	lines := got.Hunks[0]
	if lines[3] != (Line{changedLine, 0, "original", "before"}) || lines[4] != (Line{0, changedLine, "copy", "after"}) ||
		lines[7] != (Line{changedLine + 3, changedLine + 3, "context", "row"}) {
		t.Fatalf("wrong line numbers in repeated region: %+v", lines)
	}
	for _, over := range []string{right + "last", right + "\n", strings.Repeat("\n", MaxTextBytes)} {
		if got := compareText(left, over); got.Mode != "large" {
			t.Fatalf("accepted more than %d lines", maxLines)
		}
	}
}
