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
		var order binary.ByteOrder
		switch string(data[:2]) {
		case "\xff\xfe":
			order = binary.LittleEndian
		case "\xfe\xff":
			order = binary.BigEndian
		}
		if order != nil {
			data = data[2:]
			if len(data)%2 != 0 {
				return "", false
			}
			units := make([]uint16, len(data)/2)
			for index := range units {
				units[index] = order.Uint16(data[2*index:])
			}
			data = []byte(string(utf16.Decode(units)))
		}
	}
	if !utf8.Valid(data) || slices.Contains(data, 0) {
		return "", false
	}
	return strings.TrimPrefix(string(data), "\ufeff"), true
}

func compareText(original, copyText string) Comparison {
	// Match the displayed lines across Windows and Unix line endings.
	left := strings.Split(strings.ReplaceAll(original, "\r\n", "\n"), "\n")
	right := strings.Split(strings.ReplaceAll(copyText, "\r\n", "\n"), "\n")
	if slices.Equal(left, right) {
		return Comparison{Mode: "same"}
	}
	if len(left) > maxLines || len(right) > maxLines {
		return Comparison{Mode: "large"}
	}
	comparison := Comparison{Mode: "diff"}
	matcher := difflib.NewMatcher(left, right)
	for _, group := range matcher.GetGroupedOpCodes(3) {
		var lines []Line
		for _, op := range group {
			if op.Tag == 'e' {
				for i := op.I1; i < op.I2; i++ {
					lines = append(lines, Line{i + 1, op.J1 + i - op.I1 + 1, "context", left[i]})
				}
				continue
			}
			for i := op.I1; i < op.I2; i++ {
				lines = append(lines, Line{i + 1, 0, "original", left[i]})
			}
			for j := op.J1; j < op.J2; j++ {
				lines = append(lines, Line{0, j + 1, "copy", right[j]})
			}
		}
		comparison.Hunks = append(comparison.Hunks, lines)
	}
	return comparison
}
