package projects

import "testing"

func TestStorageComponentsEscapeWindowsPathNames(t *testing.T) {
	for original, want := range map[string]string{
		"BlueBird": "BlueBird", "기본": "기본", "..": "%2E%2E", "A/B": "A%2FB", "NUL.txt": "%4EUL.txt",
	} {
		if got := storageComponent(original); got != want || !validStorageComponent(got) {
			t.Errorf("storageComponent(%q) = %q, want %q", original, got, want)
		}
	}
}
