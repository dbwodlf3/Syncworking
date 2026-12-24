package process

import "testing"

func TestConsoleTextFromCodePage(t *testing.T) {
	// "Cannot find the file." as a Korean console program prints it.
	korean := []byte("\xc6\xc4\xc0\xcf\xc0\xbb \xc3\xa3\xc0\xbb \xbc\xf6 \xbe\xf8\xbd\xc0\xb4\xcf\xb4\xd9.\r\n")
	if got := fromCodePage(949, korean); got != "파일을 찾을 수 없습니다.\r\n" {
		t.Fatalf("decoded %q", got)
	}
}
