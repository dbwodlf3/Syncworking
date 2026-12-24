package process

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestConsoleTextKeepsUTF8Lines(t *testing.T) {
	got := ConsoleText([]byte("완료\n\xc6\xc4\xc0\xcf\n끝"))
	if !utf8.ValidString(got) || !strings.HasPrefix(got, "완료\n") || !strings.HasSuffix(got, "\n끝") {
		t.Fatalf("converted to %q", got)
	}
}
