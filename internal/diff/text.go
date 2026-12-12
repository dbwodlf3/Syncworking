package diff

import (
	"encoding/binary"
	"io"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
)

const (
	MaxTextBytes = 512 * 1024
	maxLines     = 4000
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
	// Keep only the displayed context around the changed span. Otherwise the
	// matcher's frequent-line heuristic can mark a long repeated suffix as edited.
	const contextLines = 3
	n := min(len(left), len(right))
	start, end := 0, 0
	for start < n && left[start] == right[start] {
		start++
	}
	for end < n-start && left[len(left)-1-end] == right[len(right)-1-end] {
		end++
	}
	start, end = max(0, start-contextLines), max(0, end-contextLines)
	left, right = left[start:len(left)-end], right[start:len(right)-end]
	comparison := Comparison{Mode: "diff"}
	matcher := difflib.NewMatcher(left, right)
	for _, group := range matcher.GetGroupedOpCodes(contextLines) {
		var lines []Line
		for _, op := range group {
			if op.Tag == 'e' {
				for i := op.I1; i < op.I2; i++ {
					lines = append(lines, Line{start + i + 1, start + op.J1 + i - op.I1 + 1, "context", left[i]})
				}
				continue
			}
			for i := op.I1; i < op.I2; i++ {
				lines = append(lines, Line{start + i + 1, 0, "original", left[i]})
			}
			for j := op.J1; j < op.J2; j++ {
				lines = append(lines, Line{0, start + j + 1, "copy", right[j]})
			}
		}
		comparison.Hunks = append(comparison.Hunks, lines)
	}
	return comparison
}
