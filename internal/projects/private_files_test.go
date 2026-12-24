package projects

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSyncRulesProtectPrivateNames(t *testing.T) {
	template, err := os.ReadFile("../../stignore.template")
	if err != nil {
		t.Fatal(err)
	}
	protected, _, marked := strings.Cut(string(template), "// Add project rules here")
	if !marked {
		t.Fatal("the template has no protected block")
	}
	var rules []string
	for line := range strings.Lines(protected) {
		rule := strings.TrimSuffix(strings.TrimSpace(line), "{,~*}")
		if rule == "" || strings.HasPrefix(rule, "//") {
			continue
		}
		rules = append(rules, rule)
		if !IsPrivateName(strings.ReplaceAll(rule, "*", "x")) {
			t.Errorf("only sync protects %q", rule)
		}
	}
	for _, name := range slices.Concat(privateNames, privateFilePatterns) {
		if !slices.Contains(rules, name) {
			t.Errorf("sync does not protect %q", name)
		}
	}
}

func TestPrivateCredentialNames(t *testing.T) {
	for _, name := range []string{".npmrc", ".pypirc", ".docker", ".kube", "key.ppk", "settings.local.toml", ".mcp.json"} {
		for _, variant := range []string{name, strings.ToUpper(name), name + "~", strings.ToUpper(name) + "~old"} {
			if !IsPrivateName(variant) {
				t.Errorf("expected %q to stay private", variant)
			}
		}
	}
	for _, name := range []string{".npmrc.example", ".dockerignore", ".kubernetes", "key.ppk.txt", "settings.locale.toml", "mcp.json"} {
		if IsPrivateName(name) {
			t.Errorf("unexpected exclusion for %q", name)
		}
	}
}
