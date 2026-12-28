package agentworker

import (
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
)

// Exercise actual argv, stdio and process lifetimes without using either
// provider account. This test executable stands in for the native CLI.
func TestMain(m *testing.M) {
	if provider := os.Getenv("SYNCWORKING_FIXTURE_SESSION"); provider != "" {
		args := os.Args[1:]
		line := strings.Join(args, " ")
		if line == "login status" || line == "auth status" || line == "login --status" {
			os.Exit(0)
		}
		dir, _ := os.Getwd()
		data, _ := io.ReadAll(os.Stdin)
		if !strings.HasPrefix(filepath.Base(dir), "turn-") || !strings.Contains(string(data), "private fixture text") ||
			strings.Contains(line, "private fixture text") || os.Getenv("OPENAI_API_KEY") != "" || os.Getenv("ANTHROPIC_API_KEY") != "" {
			os.Exit(2)
		}
		switch provider {
		case "codex":
			i := slices.Index(args, "--output-last-message")
			if i < 0 || !slices.Contains(args, "read-only") || !slices.Contains(args, "--ephemeral") ||
				os.Getenv("CODEX_HOME") != os.Getenv("SYNCWORKING_FIXTURE_DIRECTORY") || os.WriteFile(args[i+1], []byte("result"), 0600) != nil {
				os.Exit(3)
			}
		case "claude":
			if !slices.Contains(args, "--no-session-persistence") || !slices.Contains(args, "--strict-mcp-config") ||
				os.Getenv("CLAUDE_CONFIG_DIR") != os.Getenv("SYNCWORKING_FIXTURE_DIRECTORY") {
				os.Exit(4)
			}
			os.Stdout.WriteString("result")
		case "antigravity":
			if !strings.Contains(line, "strict") || !strings.Contains(line, "--input-format stream-json") || !strings.Contains(string(data), `"event":"user"`) {
				os.Exit(5)
			}
			os.Stdout.WriteString(`{"event":"init"}{"event":"result","result":{"status":"SUCCESS","response":"result"}}`)
		case "limited":
			os.Stderr.WriteString("429 quota exceeded, confidential diagnostic")
			os.Exit(1)
		}
		os.Exit(0)
	}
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
		reply := cmp.Or(os.Getenv("SYNCWORKING_FIXTURE_REPLY"), "review reply") + "\n"
		if !strings.HasPrefix(filepath.Base(wd), "syncworking-review-") || !strings.Contains(string(data), "fixture peer text") || strings.Contains(strings.Join(args, " "), "fixture peer text") {
			os.Exit(2)
		}
		switch name {
		case "claude":
			i := slices.Index(args, "--tools")
			if i < 0 || args[i+1] != "" || !slices.Contains(args, "--strict-mcp-config") {
				os.Exit(3)
			}
			os.Stdout.WriteString(reply)
		case "codex":
			i := slices.Index(args, "--output-last-message")
			if i < 0 || !slices.Contains(args, "read-only") || !slices.Contains(args, "--ignore-user-config") {
				os.Exit(3)
			}
			if err := os.WriteFile(args[i+1], []byte(reply), 0600); err != nil {
				os.Exit(4)
			}
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestAccountSessionProviders(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, home := t.TempDir(), t.TempDir()
	t.Setenv("SYNCWORKING_FIXTURE_DIRECTORY", home)
	t.Setenv("OPENAI_API_KEY", "fixture")
	t.Setenv("ANTHROPIC_API_KEY", "fixture")
	turn := handoff.ModelTurn{Instructions: "private fixture text", OutputName: "change.patch"}
	for _, name := range []string{"codex", "claude", "antigravity", "limited"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SYNCWORKING_FIXTURE_SESSION", name)
			c := SessionClient{Installation: Installation{Path: exe, Name: name}, Home: home}
			if name == "limited" {
				c.Name = "codex"
			}
			if !c.SignedIn(t.Context(), dir) {
				t.Fatal("login probe")
			}
			got, err := c.Run(t.Context(), dir, turn)
			if name == "limited" {
				if !errors.Is(err, ErrQuota) || got != "" {
					t.Fatal("private diagnostic leaked", got, err)
				}
			} else if got != "result" || err != nil {
				t.Fatal(got, err)
			}
			if items, err := os.ReadDir(dir); err != nil || len(items) != 0 {
				t.Fatal("session directory left behind")
			}
		})
	}
}

func TestCodexHeadroom(t *testing.T) {
	for _, tt := range []struct {
		raw            string
		known, blocked bool
		left           int
	}{
		{`{"rateLimits":{"primary":{"usedPercent":10},"secondary":{"usedPercent":80}}}`, true, false, 20},
		{`{"rateLimits":{"primary":{"usedPercent":100}}}`, true, true, 0},
		{`{"rateLimits":{"spendControlReached":true}}`, false, true, 0},
		{`{"ordinaryUsageAllowed":false,"rateLimits":{"secondary":{"usedPercent":1}}}`, true, true, 99},
		{`{"rateLimits":{"primary":{"usedPercent":-1}}}`, false, false, 0},
		{`{"accountId":"private","rateLimits":{}}`, false, false, 0},
		{`null`, false, false, 0},
	} {
		q := codexHeadroom([]byte(tt.raw))
		if q.Known != tt.known || q.Blocked != tt.blocked || q.RemainingPercent != tt.left {
			t.Fatal(tt.raw, q)
		}
	}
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
			if got := (Installation{Name: name, Path: exe}).Login(t.Context(), dir); got != want {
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

func TestClaudeOfTheDesktopApp(t *testing.T) {
	programs := map[string][]string{
		"windows": {"Claude/claude-code/2.1.8/claude.exe", "Claude-Data/package/claude-code/2.1.10/build/claude.exe", "Claude-Data/package/claude-code/2.1.9/build/claude.exe"},
		"darwin":  {"Library/Application Support/Claude/claude-code/2.1.10/claude.app/Contents/MacOS/claude", "Library/Application Support/Claude/claude-code/2.1.9/claude.app/Contents/MacOS/claude"},
	}[runtime.GOOS]
	if programs == nil {
		t.Skip("the desktop app is for Windows and macOS")
	}
	home, standalone, shared := t.TempDir(), t.TempDir(), t.TempDir()
	for _, name := range []string{"HOME", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(name, home)
	}
	write := func(path string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0700), os.WriteFile(path, nil, 0700)); err != nil {
			t.Fatal(err)
		}
	}
	latest := ""
	for i, name := range programs {
		path := filepath.Join(home, filepath.FromSlash(name))
		write(path)
		age := time.Duration(i+1) * time.Hour
		if strings.Contains(name, "/2.1.10/") {
			latest, age = path, time.Minute
		}
		if err := os.Chtimes(path, time.Time{}, time.Now().Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := findInstallation("claude", nil, []string{shared}); !ok || got.Path != latest || !got.AppLogin {
		t.Error("missed the latest CLI of the desktop app", got)
	}
	if got, ok := findInstallation("claude", nil, []string{home}); ok {
		t.Error("used an executable from a share", got)
	}
	own := nativeCandidates(standalone, "claude")[0]
	write(own)
	if got, ok := findInstallation("claude", []string{standalone}, nil); !ok || got.Path != own || got.AppLogin {
		t.Error("the desktop app hid a CLI with its own login", got)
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
			agent, packet := Installation{Name: name, Path: exe}.Agent(), map[string]string{"question": "fixture peer text"}
			reply, err := agent.Run(t.Context(), "Review", packet)
			if err != nil || reply != "review reply" {
				t.Fatal(reply, err)
			}
			t.Setenv("SYNCWORKING_FIXTURE_REPLY", strings.Repeat("검토 결과 ", 400))
			reply, err = agent.Text(t.Context(), "Review", packet)
			if err != nil || len(reply) > recordBytes || len(reply) < recordBytes-16 || !utf8.ValidString(reply) || !strings.HasSuffix(reply, " […]") {
				t.Fatal("a long review was not shortened", len(reply), err)
			}
		})
	}
}
