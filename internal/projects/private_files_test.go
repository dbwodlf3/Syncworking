package projects

import (
	"strings"
	"testing"
)

func TestPrivateCredentialNames(t *testing.T) {
	for _, name := range []string{".npmrc", ".pypirc", ".docker", ".kube", "key.ppk", "settings.local.toml"} {
		for _, variant := range []string{name, strings.ToUpper(name), name + "~", strings.ToUpper(name) + "~old"} {
			if !IsPrivateName(variant) {
				t.Errorf("expected %q to stay private", variant)
			}
		}
	}
	for _, name := range []string{".npmrc.example", ".dockerignore", ".kubernetes", "key.ppk.txt", "settings.locale.toml"} {
		if IsPrivateName(name) {
			t.Errorf("unexpected exclusion for %q", name)
		}
	}
}
