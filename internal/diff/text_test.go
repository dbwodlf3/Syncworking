package diff

import (
	"bytes"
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
