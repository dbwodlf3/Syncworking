package process

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/testlink"
)

func TestLocalFileChecksLinksAndKeepsTheChosenName(t *testing.T) {
	base := t.TempDir()
	path := func(name string) string { return filepath.Join(base, filepath.FromSlash(name)) }
	for _, name := range []string{"tools/versions/2/tool", "shared/tool"} {
		if err := os.MkdirAll(filepath.Dir(path(name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path(name), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	testlink.Directory(t, path("tools/current"), path("tools/versions/2"))
	testlink.Directory(t, path("alias"), path("shared"))
	testlink.Directory(t, path("shared/away"), path("tools/versions/2"))
	testlink.Directory(t, path("tools/detour"), path("shared/away"))
	for _, test := range []struct {
		name, folder string
		accepted     bool
	}{
		{"tools/current/tool", "shared", true},
		{"tools/current/tool", "alias", true},
		{"tools/current/tool", "missing", true},
		{"tools/current/tool", "tools/versions", false},
		{"tools/versions/2/tool", "tools/current", false},
		{"alias/tool", "shared", false},
		{"shared/tool", "alias", false},
		// The file is outside, but a peer can replace the link that leads to it.
		{"alias/away/tool", "shared", false},
		{"tools/detour/tool", "shared", false},
		{"tools/current", "shared", false},
		{"tools/current/missing", "shared", false},
	} {
		name, ok := LocalFile(path(test.name), []string{"", path(test.folder)})
		if ok != test.accepted || (ok && name != path(test.name)) {
			t.Errorf("%s with %s shared: %q, %v", test.name, test.folder, name, ok)
		}
	}
	if _, ok := LocalFile("tool", nil); ok {
		t.Error("accepted a relative name")
	}
}
