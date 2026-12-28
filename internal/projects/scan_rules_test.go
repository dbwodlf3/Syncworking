package projects

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestScanExclusionsFromTemplate(t *testing.T) {
	data, err := os.ReadFile("../../stignore.template")
	if err != nil {
		t.Fatal(err)
	}
	skip := ScanExclusions(strings.Split(string(data), "\n"))
	for _, dir := range []string{
		"build", "outputs", "dist", "artifacts", "test-results", "qa-results",
		"coverage", "playwright-report", "packages/web/node_modules", "nested/.cache",
	} {
		if !skip(filepath.FromSlash(dir)) {
			t.Errorf("would descend into %q", dir)
		}
	}
	for _, dir := range []string{
		"tests", "qa", "tests/fixtures/dist", "src/build", "handoffs", "assets",
		"docs/outputs", "packages/tool/Library", "samples/Documentation~",
	} {
		if skip(filepath.FromSlash(dir)) {
			t.Errorf("would hide shared directory %q", dir)
		}
	}
}

func TestScanExclusionsKeepPotentiallySharedChildren(t *testing.T) {
	fold := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	for _, tt := range []struct {
		rules, dir string
		want       bool
	}{
		{"\uFEFF/build\r\n/outputs\r\n", "build", true},
		{"/build", "Build", fold},
		{"(?d)(?i)/build", "Build", true},
		{"/games/*/Library", "games/one/Library", true},
		{"/games/*/Library", "games/one/Packages/Library", false},
		{"!/dist/source\n/dist\n/outputs", "dist", false},
		{"!/dist/source\n/dist\n/outputs", "outputs", true},
		{"(?i)!/DIST/source\n/dist", "dist", false},
		{"!keep.txt\n/build", "build", false},
		{"!/a*/keep.txt\n/artifacts", "artifacts", false},
		{"#include more\n/build", "build", false},
		{"/build\n!/build/keep.txt", "build", true},
		{"/out/**/cache", "out/test/cache", false},
	} {
		if got := ScanExclusions(strings.Split(tt.rules, "\n"))(filepath.FromSlash(tt.dir)); got != tt.want {
			t.Errorf("%q, %q: skip = %t", tt.rules, tt.dir, got)
		}
	}
}
