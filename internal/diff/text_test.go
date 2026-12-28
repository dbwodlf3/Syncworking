package diff

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestActivityTextDetectionMatchesPreview(t *testing.T) {
	for _, data := range [][]byte{
		nil, []byte("Hello\n안녕하세요"), []byte("\ufeffwith a marker"),
		{0xff, 0xfe, 'a', 0}, {0xfe, 0xff, 0xd8, 0x3d, 0xde, 0x00},
		{0xff, 0xfe, 0x00, 0xd8}, {0xfe, 0xff, 0}, {'a', 0, 'b'}, {0xff},
		bytes.Repeat([]byte{'x'}, MaxTextBytes), bytes.Repeat([]byte{'x'}, MaxTextBytes+1),
	} {
		if IsText(data) != (FromBytes(data).Mode == "text") {
			t.Fatalf("activity and preview disagree for %d bytes", len(data))
		}
	}
}

func TestAlignmentAcrossPackedRows(t *testing.T) {
	// Equal scores on either side of a four-cell boundary must still give
	// the same context and line numbers, even for duplicate lines.
	for width := 5; width <= 12; width++ {
		left := []string{"a", "b", "a", "x", "c"}
		right := append([]string{"b", "a", "b", "y"}, slices.Repeat([]string{"c"}, width-4)...)
		lines := align(left, right, 2)
		var a, b []string
		context := 0
		for _, line := range lines {
			if line.Kind == "context" {
				context++
			}
			if line.OriginalLine != 0 {
				a = append(a, line.Text)
				if line.OriginalLine != 2+len(a) {
					t.Fatal("incorrect original line", line)
				}
			}
			if line.CopyLine != 0 {
				b = append(b, line.Text)
				if line.CopyLine != 2+len(b) {
					t.Fatal("incorrect copy line", line)
				}
			}
		}
		if context != 3 || !slices.Equal(a, left) || !slices.Equal(b, right) {
			t.Fatalf("width %d: %v", width, lines)
		}
	}
}

func TestIndependentReplacementsDoNotNeedAScoreTable(t *testing.T) {
	left := slices.Repeat([]string{"context"}, maxLines)
	right := slices.Clone(left)
	left[0], left[1], left[maxLines-1] = "one", "two", "three"
	right[0], right[1], right[maxLines-1] = "하나", "둘", "셋"
	if table, matches := alignment(left, right); len(table) != 0 || matches != maxLines-3 {
		t.Errorf("got %d bytes of choices for %d matches", len(table), matches)
	}
	parts := hunks(align(left, right, 0))
	first := []Line{{1, 0, "original", "one"}, {2, 0, "original", "two"}, {0, 1, "copy", "하나"}, {0, 2, "copy", "둘"}}
	if len(parts) != 2 || len(parts[0]) != 7 || !slices.Equal(parts[0][:4], first) ||
		len(parts[1]) != 5 || parts[1][4] != (Line{0, maxLines, "copy", "셋"}) {
		t.Error("lost adjacent edits, context, or line numbers")
	}
}

func BenchmarkLongComparison(b *testing.B) {
	var left, right []string
	for i := range maxLines {
		line := fmt.Sprintf("The count %04d", i)
		left = append(left, line)
		if i == 0 || i == maxLines-1 {
			line = fmt.Sprintf("Different %04d", i)
		}
		right = append(right, line)
	}
	a, z := strings.Join(left, "\n"), strings.Join(right, "\n")
	b.ReportAllocs()
	for b.Loop() {
		if got := compareText(a, z); len(got.Hunks) != 2 {
			b.Fatal("lost one of the changes")
		}
	}
}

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

func TestConflictComparisonFindsEditsBetweenRepeatedLines(t *testing.T) {
	rows := slices.Repeat([]string{"row"}, 250)
	edited := slices.Clone(rows)
	edited[9], edited[199] = "first", "second"
	got := compareText(strings.Join(rows, "\n"), strings.Join(edited, "\n"))
	if len(got.Hunks) != 2 {
		t.Fatalf("two distant edits gave %d hunks", len(got.Hunks))
	}
	for i, line := range []int{10, 200} {
		hunk := got.Hunks[i]
		if len(hunk) != 8 || hunk[3] != (Line{line, 0, "original", "row"}) || hunk[4] != (Line{0, line, "copy", edited[line-1]}) {
			t.Errorf("edit of line %d: %+v", line, hunk)
		}
	}
}

// Every letter is a line, and hunks are separated by a bar.
func TestConflictComparisonHunks(t *testing.T) {
	for _, tc := range []struct{ original, copy, want string }{
		{"abcdefgh", "Xbcdefgh", "-a+X b c d"},
		{"abcdefgh", "abcdefg", " e f g-h"},
		{"abcd", "aXYd", " a-b-c+X+Y d"},
		{"abc", "cab", "+c a b-c"},
		{"abcd", "badc", "-a b-c+a d+c"},

		{"a123456b", "A123456B", "-a+A 1 2 3 4 5 6-b+B"},
		{"a1234567b", "A1234567B", "-a+A 1 2 3| 5 6 7-b+B"},
	} {
		left, right := strings.Split(tc.original, ""), strings.Split(tc.copy, "")
		var hunks []string
		for _, lines := range compareText(strings.Join(left, "\n"), strings.Join(right, "\n")).Hunks {
			var hunk strings.Builder
			for _, line := range lines {
				hunk.WriteString(map[string]string{"context": " ", "original": "-", "copy": "+"}[line.Kind] + line.Text)
				if line.Kind != "copy" && left[line.OriginalLine-1] != line.Text || line.Kind != "original" && right[line.CopyLine-1] != line.Text {
					t.Errorf("%s and %s: wrong number in %+v", tc.original, tc.copy, line)
				}
			}
			hunks = append(hunks, hunk.String())
		}
		if got := strings.Join(hunks, "|"); got != tc.want {
			t.Errorf("%s and %s: %q, want %q", tc.original, tc.copy, got, tc.want)
		}
	}
}
