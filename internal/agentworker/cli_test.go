package agentworker

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Exercise actual argv, stdio and process lifetimes without using either
// provider account. This test executable stands in for the native CLI.
func TestMain(m *testing.M) {
	if status := os.Getenv("SYNCWORKING_FIXTURE_LOGIN"); status != "" {
		wd, _ := os.Getwd()
		want := []string{"login", "status"}
		if os.Getenv("SYNCWORKING_FIXTURE_CLIENT") == "claude" {
			want = []string{"auth", "status"}
		}
		if !slices.Equal(os.Args[1:], want) || wd != os.Getenv("SYNCWORKING_FIXTURE_DIRECTORY") {
			os.Exit(2)
		}
		os.Stdout.WriteString("fixture account details")
		code, _ := strconv.Atoi(status)
		os.Exit(code)
	}
	if name := os.Getenv("SYNCWORKING_FIXTURE_AGENT"); name != "" {
		args := os.Args[1:]
		data, _ := io.ReadAll(os.Stdin)
		wd, _ := os.Getwd()
		if !strings.HasPrefix(filepath.Base(wd), "syncworking-review-") || !strings.Contains(string(data), "fixture peer text") || strings.Contains(strings.Join(args, " "), "fixture peer text") {
			os.Exit(2)
		}
		switch name {
		case "claude":
			i := slices.Index(args, "--tools")
			if i < 0 || args[i+1] != "" || !slices.Contains(args, "--strict-mcp-config") {
				os.Exit(3)
			}
			os.Stdout.WriteString("review reply\n")
		case "codex":
			i := slices.Index(args, "--output-last-message")
			if i < 0 || !slices.Contains(args, "read-only") || !slices.Contains(args, "--ignore-user-config") {
				os.Exit(3)
			}
			if err := os.WriteFile(args[i+1], []byte("review reply\n"), 0600); err != nil {
				os.Exit(4)
			}
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLoginUsesNativeStatusOnly(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("SYNCWORKING_FIXTURE_DIRECTORY", dir)
	for _, name := range []string{"codex", "claude"} {
		t.Setenv("SYNCWORKING_FIXTURE_CLIENT", name)
		for exit, want := range map[string]string{"0": "signed-in", "1": "signed-out", "3": "unavailable"} {
			t.Setenv("SYNCWORKING_FIXTURE_LOGIN", exit)
			if got := (Installation{name, exe}).Login(t.Context(), dir); got != want {
				t.Fatalf("%s returned %s, want %s", name, got, want)
			}
		}
	}
}

func TestNativeDiscoverySkipsSharedExecutables(t *testing.T) {
	shared, local := t.TempDir(), t.TempDir()
	for _, dir := range []string{shared, local} {
		if err := os.WriteFile(nativeCandidates(dir, "claude")[0], []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	got, ok := findInstallation("claude", []string{shared, local}, []string{shared})
	if !ok || got.Path != nativeCandidates(local, "claude")[0] {
		t.Fatal("used an executable from a share", got)
	}
}

func TestLocalReviewCLI(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "claude"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SYNCWORKING_FIXTURE_AGENT", name)
			reply, err := runCLI(t.Context(), name, exe, "Review", map[string]string{"question": "fixture peer text"})
			if err != nil || reply != "review reply" {
				t.Fatal(reply, err)
			}
		})
	}
}
