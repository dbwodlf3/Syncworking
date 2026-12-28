package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestLocalOutputDefaultsUpgrade(t *testing.T) {
	template := strings.ReplaceAll(testIgnoreTemplate(t), "\r\n", "\n")
	protected, defaults, _ := strings.Cut(template, projectRulesMarker+"\n")
	protected += projectRulesMarker + "\n"
	before, rest, _ := strings.Cut(defaults, "\n// Generated builds")
	_, after, _ := strings.Cut(rest, "\nlogs\n")
	previous := before + "logs\n" + after
	early := func(s string) string {
		common, _, _ := strings.Cut(s, ".DS_Store\n")
		_, tilde, _ := strings.Cut(s, "// Share the contents")
		return strings.Replace(common, ".vs\n", "", 1) + ".DS_Store\n\n// Share the contents" + tilde
	}
	const custom = "\n// Team exceptions\n!/dist\n/private-drafts\n"
	for _, test := range []struct{ name, old, want string }{
		{"standard", previous, defaults},
		{"project exceptions", custom + previous, custom + defaults},
		{"earlier defaults", custom + early(previous), custom + early(defaults)},
		{"credential upgrade", previous, defaults},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, ".stignore")
			header := protected
			if test.name == "credential upgrade" {
				header = strings.Replace(header, ".mcp.json{,~*}\n", "", 1)
			}
			windows := func(s string) string { return "\uFEFF" + strings.ReplaceAll(s, "\n", "\r\n") }
			if err := os.WriteFile(file, []byte(windows(header+test.old)), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := prepareIgnores(dir, template); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(file)
				if err != nil || string(got) != windows(protected+test.want) {
					t.Fatalf("unexpected upgrade: %v\n%s", err, got)
				}
				if projects.ExcludingRule(string(got), "qa-results/frame.png") != "/qa-results" ||
					strings.Contains(test.old, custom) && projects.ExcludingRule(string(got), "dist/input.js") != "" {
					t.Fatal("lost an exclusion or a project exception")
				}
			}
		})
	}
	for _, edited := range []string{
		strings.Replace(previous, "/build\n", "", 1),
		previous + "/custom\n",
		strings.Replace(defaults, "/artifacts\n", "", 1),
	} {
		if got := addOutputDefaults(projectRulesMarker+"\n"+edited, defaults, "\n"); got != projectRulesMarker+"\n"+edited {
			t.Fatal("overwrote a customized set of optional defaults")
		}
	}
}
