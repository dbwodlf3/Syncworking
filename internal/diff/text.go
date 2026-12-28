package diff

import (
	"bytes"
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
	text, ok := decodeText(data, true)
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

// IsText applies the preview rules without building a second copy of the
// text. Activity recording only needs to know whether a comparison is possible.
func IsText(data []byte) bool {
	if len(data) > MaxTextBytes {
		return false
	}
	_, ok := decodeText(data, false)
	return ok
}

func decodeText(data []byte, preview bool) (string, bool) {
	if len(data) >= 2 {
		switch string(data[:2]) {
		case "\xff\xfe":
			return decodeUTF16(data[2:], binary.LittleEndian, preview)
		case "\xfe\xff":
			return decodeUTF16(data[2:], binary.BigEndian, preview)
		}
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	if !preview {
		return "", true
	}
	return strings.TrimPrefix(string(data), "\ufeff"), true
}

// Decoding an unpaired surrogate as U+FFFD could make two different
// conflict copies appear identical. Preserve a literal U+FFFD in valid text.
func decodeUTF16(data []byte, order binary.ByteOrder, preview bool) (string, bool) {
	if len(data)%2 != 0 {
		return "", false
	}
	var text strings.Builder
	if preview {
		text.Grow(len(data))
	}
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
		if preview {
			text.WriteRune(r)
		}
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

// The score of a cell depends only on its right, lower and diagonal
// neighbors. Keep one row of lengths. The return path only needs two
// bits per cell: prefer the original, prefer the copy, or decide a tie.
const (
	preferOriginal = 1
	preferCopy     = 2
)

// Matching equal positions gives a longest common subsequence if neither
// side of any replacement occurs on the other side. Limit full searches
// for replacements before falling back to the score table.
func independentReplacements(left, right []string) (int, bool) {
	if len(left) != len(right) {
		return 0, false
	}
	changes := 0
	for i, line := range left {
		if line == right[i] {
			continue
		}
		changes++
		if changes > 16 || slices.Contains(right, line) || slices.Contains(left, right[i]) {
			return 0, false
		}
	}
	return changes, true
}

func alignment(left, right []string) (choices []byte, matches int) {
	if changes, ok := independentReplacements(left, right); ok {
		return nil, len(left) - changes
	}
	// Intern lines once instead of comparing their text in every cell.
	codes := make(map[string]uint16, len(right))
	rightIDs := make([]uint16, len(right))
	for j, line := range right {
		if codes[line] == 0 {
			codes[line] = uint16(len(codes) + 1) // At most maxLines + 1.
		}
		rightIDs[j] = codes[line]
	}
	width := len(right)
	scores := make([]uint16, width+1)
	for i := len(left) - 1; i >= 0; i-- {
		id := codes[left[i]]
		if choices == nil {
			if id == 0 {
				continue // No line in this suffix occurs on the other side.
			}
			choices = make([]byte, (len(left)*width+3)/4)
		}
		var diagonal uint16
		for j := width - 1; j >= 0; j-- {
			down, across := scores[j], scores[j+1]
			at := i*width + j
			switch {
			case id == rightIDs[j]:
				scores[j] = diagonal + 1
			case down > across:
				choices[at/4] |= preferOriginal << (2 * (at % 4))
			case down < across:
				scores[j] = across
				choices[at/4] |= preferCopy << (2 * (at % 4))
			}
			diagonal = down
		}
	}
	return choices, int(scores[0])
}

// align keeps as many lines as possible as context, in the order of both sides.
func align(left, right []string, start int) []Line {
	choices, matches := alignment(left, right)
	lines := make([]Line, 0, len(left)+len(right)-matches)
	fromLeft, fromRight := 0, 0
	flush := func(i, j int) {
		for ; fromLeft < i; fromLeft++ {
			lines = append(lines, Line{start + fromLeft + 1, 0, "original", left[fromLeft]})
		}
		for ; fromRight < j; fromRight++ {
			lines = append(lines, Line{0, start + fromRight + 1, "copy", right[fromRight]})
		}
	}
	for i, j := 0, 0; matches > 0 && i < len(left) && j < len(right); {
		if left[i] == right[j] {
			flush(i, j)
			lines = append(lines, Line{start + i + 1, start + j + 1, "context", left[i]})
			i, j = i+1, j+1
			fromLeft, fromRight = i, j
			matches--
			continue
		}
		if choices == nil { // An isolated replacement. Flush adjacent edits together.
			i++
			j++
			continue
		}
		// Alternate sides on ties to keep a replacement beside the removed line.
		at := i*len(right) + j
		choice := choices[at/4] >> (2 * (at % 4)) & 3
		if choice == preferOriginal || choice == 0 && i-fromLeft <= j-fromRight {
			i++
		} else {
			j++
		}
	}
	flush(len(left), len(right))
	return lines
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
