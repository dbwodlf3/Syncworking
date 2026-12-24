package diff

import (
	"encoding/binary"
	"io"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	MaxTextBytes = 512 * 1024
	maxLines     = 4000
	contextLines = 3 // Shown before and after a change.
)

type Preview struct {
	Mode string
	Text string
}

type Comparison struct {
	Mode  string
	Hunks [][]Line
}

type Line struct {
	OriginalLine int
	CopyLine     int
	Kind         string
	Text         string
}

func Read(r io.Reader) (Preview, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxTextBytes+1))
	if err != nil {
		return Preview{}, err
	}
	return FromBytes(data), nil
}

func FromBytes(data []byte) Preview {
	if len(data) > MaxTextBytes {
		return Preview{Mode: "large"}
	}
	text, ok := decodeText(data)
	if !ok {
		return Preview{Mode: "binary"}
	}
	return Preview{Mode: "text", Text: text}
}

func Compare(original, copy Preview) Comparison {
	if original.Mode == "large" || copy.Mode == "large" {
		return Comparison{Mode: "large"}
	}
	if original.Mode != "text" || copy.Mode != "text" {
		return Comparison{Mode: "binary"}
	}
	return compareText(original.Text, copy.Text)
}

func decodeText(data []byte) (string, bool) {
	if len(data) >= 2 {
		switch string(data[:2]) {
		case "\xff\xfe":
			return decodeUTF16(data[2:], binary.LittleEndian)
		case "\xfe\xff":
			return decodeUTF16(data[2:], binary.BigEndian)
		}
	}
	if !utf8.Valid(data) || slices.Contains(data, 0) {
		return "", false
	}
	return strings.TrimPrefix(string(data), "\ufeff"), true
}

// Decoding an unpaired surrogate as U+FFFD could make two different
// conflict copies appear identical. Preserve a literal U+FFFD in valid text.
func decodeUTF16(data []byte, order binary.ByteOrder) (string, bool) {
	if len(data)%2 != 0 {
		return "", false
	}
	var text strings.Builder
	text.Grow(len(data))
	for len(data) > 0 {
		r := rune(order.Uint16(data))
		data = data[2:]
		if r == 0 {
			return "", false
		}
		if utf16.IsSurrogate(r) {
			if len(data) == 0 {
				return "", false
			}
			r = utf16.DecodeRune(r, rune(order.Uint16(data)))
			if r == utf8.RuneError {
				return "", false
			}
			data = data[2:]
		}
		text.WriteRune(r)
	}
	return text.String(), true
}

func compareText(original, copyText string) Comparison {
	// Match the displayed lines across Windows and Unix line endings.
	original = strings.ReplaceAll(original, "\r\n", "\n")
	copyText = strings.ReplaceAll(copyText, "\r\n", "\n")
	if original == copyText {
		return Comparison{Mode: "same"}
	}
	// Count before allocating a slice per side. A final newline terminates
	// the last line and remains visible in the comparison.
	if strings.Count(strings.TrimSuffix(original, "\n"), "\n") >= maxLines ||
		strings.Count(strings.TrimSuffix(copyText, "\n"), "\n") >= maxLines {
		return Comparison{Mode: "large"}
	}
	left, right := strings.Split(original, "\n"), strings.Split(copyText, "\n")
	// Align only the changed span and its context.
	n := min(len(left), len(right))
	start, end := 0, 0
	for start < n && left[start] == right[start] {
		start++
	}
	for end < n-start && left[len(left)-1-end] == right[len(right)-1-end] {
		end++
	}
	start, end = max(0, start-contextLines), max(0, end-contextLines)
	lines := align(left[start:len(left)-end], right[start:len(right)-end], start)
	return Comparison{Mode: "diff", Hunks: hunks(lines)}
}

// align keeps as many lines as possible as context, in the order of both sides.
func align(left, right []string, start int) []Line {
	// For each pair of positions, the most lines that the rest of both sides
	// can have in common.
	width := len(right) + 1
	common := make([]uint16, (len(left)+1)*width)
	for i := len(left) - 1; i >= 0; i-- {
		for j := len(right) - 1; j >= 0; j-- {
			if at := i*width + j; left[i] == right[j] {
				common[at] = common[at+width+1] + 1
			} else {
				common[at] = max(common[at+width], common[at+1])
			}
		}
	}
	// Repeated lines can leave a choice. Then the sides take turns, so that an
	// edited line stays next to its replacement.
	var lines, removed, added []Line
	for i, j := 0, 0; i < len(left) || j < len(right); {
		at := i*width + j
		switch {
		case i < len(left) && j < len(right) && left[i] == right[j]:
			lines = append(append(lines, removed...), added...)
			lines = append(lines, Line{start + i + 1, start + j + 1, "context", left[i]})
			removed, added = removed[:0], added[:0]
			i, j = i+1, j+1
		case i < len(left) && (j == len(right) || common[at+width] > common[at+1] ||
			common[at+width] == common[at+1] && len(removed) <= len(added)):
			removed = append(removed, Line{start + i + 1, 0, "original", left[i]})
			i++
		default:
			added = append(added, Line{0, start + j + 1, "copy", right[j]})
			j++
		}
	}
	return append(append(lines, removed...), added...)
}

// hunks leaves out what lies between distant changes. The given lines start
// and end near a change.
func hunks(lines []Line) [][]Line {
	var hunks [][]Line
	start, end := 0, 0
	for i, line := range lines {
		if line.Kind == "context" {
			continue
		}
		if i-contextLines > end {
			hunks = append(hunks, lines[start:end])
			start = i - contextLines
		}
		end = min(len(lines), i+contextLines+1)
	}
	return append(hunks, lines[start:end])
}
