package agentsetup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentworker"
)

// Codex hands its hooks to PowerShell, or to cmd where it has no shell set.
func TestHookCommandsRunInBothShells(t *testing.T) {
	program, err := os.ReadFile(endpoint(t).Program)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNCWORKING_FIXTURE_ARGS", "1")
	for _, name := range []string{"plain", "한글 폴더", "Tools (x86) & more", "100% 'mine' $HOME"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), name)
			file := filepath.Join(dir, "Syncworking.exe")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, program, 0700); err != nil {
				t.Fatal(err)
			}
			args := []string{"mcp", "-state-dir", dir, "-task-hook", "codex"}
			command, err := hookCommand(append([]string{file}, args...))
			if err != nil || needsNoQuotes(file) && !strings.HasPrefix(command, file+" ") {
				t.Fatal(command, err)
			}
			run := func(shell *exec.Cmd) {
				t.Helper()
				out, err := shell.CombinedOutput()
				var got []string
				if err != nil || json.Unmarshal(out, &got) != nil || len(got) != len(args) {
					t.Fatalf("%s: %v\n%s", command, err, out)
				}
				for i, arg := range args {
					if got[i] != arg && (i != 2 || resolved(got[i]) != resolved(arg)) {
						t.Fatal(command, got)
					}
				}
			}
			run(exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-Command", command))
			if strings.HasPrefix(command, "& ") {
				return // This path has no spelling that cmd would run as well.
			}
			cmd := exec.CommandContext(t.Context(), "cmd.exe")
			cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /C "` + command + `"`}
			run(cmd)
		})
	}
}

// Earlier releases put the program in quotes, which only cmd runs.
func TestEarlierCodexHooksAreRenewed(t *testing.T) {
	ep := endpoint(t)
	client := agentworker.Installation{Name: "codex"}
	file := filepath.Join(ep.Folder, ".codex", "hooks.json")
	if state := Configure(t.Context(), client, ep, none); state != "configured" {
		t.Fatal(state)
	}
	current := string(read(t, file))
	hook, err := ep.hook("codex")
	if err != nil {
		t.Fatal(err)
	}
	earlier := func(ep Endpoint) string {
		command := earlierHookCommand(append([]string{ep.Program}, ep.hookArgs("codex")...))
		return strings.ReplaceAll(current, quoted(hook.Command), quoted(command))
	}
	moved := ep
	moved.Program = filepath.Join(ep.Folder, "Former place", "Syncworking.exe")
	for name, previous := range map[string]Endpoint{"same program": ep, "moved program": moved} {
		write(t, file, earlier(previous))
		if state := Configure(t.Context(), client, ep, previous); state != "configured" || string(read(t, file)) != current {
			t.Fatal(name, state, string(read(t, file)))
		}
	}
	write(t, file, earlier(ep))
	if err := Remove(t.Context(), client, ep); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("left hooks of an earlier release behind", err)
	}
}
