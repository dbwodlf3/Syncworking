package projects

import (
	"os"
	"testing"
)

func TestExcludingRule(t *testing.T) {
	template, err := os.ReadFile("../../stignore.template")
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"outputs/render.png": "/outputs", "build/app.js": "/build", "web/node_modules/a/index.js": "node_modules", "logs/run.txt": "logs", "docs/run.log": "*.log",
		"scene.blend1": "*.blend[0-9]*", "a.tmp": "*.tmp",
		"docs/outputs/render.png": "", "src/build/app.js": "", "docs/guide.md": "", "scene.blend": "", "Samples~/a.txt": "", "catalogs/a.txt": "",
	} {
		if got := excludingRule(string(template), file, false); got != want {
			t.Errorf("%s: %q instead of %q", file, got, want)
		}
	}
	for _, c := range []struct{ rules, file, want string }{
		{"/data/raw\n", "data/raw/a.csv", "/data/raw"}, {"/data/raw\n", "old/data/raw/a.csv", ""}, {"data/raw\n", "old/data/raw/a.csv", "data/raw"}, {"/data/*.csv", "data/a.csv", "/data/*.csv"}, {"/data/*.csv", "data/raw/a.csv", ""},
		{"\uFEFF*.psd\r\nart\r\n", "art/a.png", "art"}, {"(?d)*.psd", "a.psd", "(?d)*.psd"}, {"// art", "art/a.png", ""},
		// The first rule that matches decides, and one that this cannot read could share the file.
		{"!keep.log\n*.log", "keep.log", ""}, {"!keep.log\n*.log", "a.log", "*.log"}, {"!docs/**\n*.log", "a.log", ""}, {"#include more.txt\n*.log", "a.log", ""}, {"a{b,c}\n**/x\n*.log", "a.log", "*.log"},
		{"Art", "art/a.png", ""}, {"(?i)Art", "aRt/a.png", "(?i)Art"}, {"!(?i)Art\n*.png", "aRt/a.png", ""},
	} {
		if got := excludingRule(c.rules, c.file, false); got != c.want {
			t.Errorf("%q, %s: %q instead of %q", c.rules, c.file, got, c.want)
		}
	}
	if excludingRule("Art", "aRt/a.png", true) != "Art" {
		t.Error("the case of a name made a difference")
	}
}
