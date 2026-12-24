package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Windows comes with PowerShell 5.1, which passes and reads text differently
// from later versions. The documented commands have to work there as they are.
func TestDocumentedPowerShellCommands(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "agent-api.md"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)```powershell\r?\n(.*?)```").FindAllStringSubmatch(string(guide), -1)
	if len(blocks) != 3 {
		t.Fatalf("the guide has %d PowerShell blocks", len(blocks))
	}
	roaming, folder := t.TempDir(), t.TempDir()
	state := filepath.Join(roaming, "Syncworking")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	putFixture(t, filepath.Join(folder, "회의.txt"), "원본 \"1\"\n")
	putFixture(t, filepath.Join(folder, "회의.sync-conflict-20261204-101000-AAAAAAA.txt"), "사본\n")
	d := testDesktop(t)
	project, err := projects.New("한글 프로젝트", []string{folder})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.registry().Save(projects.Entry{ID: project.ID, Role: "host", Project: project}); err != nil {
		t.Fatal(err)
	}
	server, err := startAgentAPI(d, state, "0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	d.scanFileConflicts()

	reporting, function, conflicts := blocks[0][1], blocks[1][1], blocks[2][1]
	// In a console that uses UTF-8, version 5.1 starts the input of another program
	// with a byte order mark unless the function prevents it.
	script := "[Console]::InputEncoding = [Text.Encoding]::UTF8\n" + function + conflicts + reporting + `
$text = @((Invoke-Syncworking GET '/projects').projects[0].name, $task.status, $task.note,
    (Invoke-Syncworking POST "$conflictPath/compare" $pair).hunks[0][0].text) -join '|'
[IO.File]::WriteAllText("$env:APPDATA\result.txt", $text)
`
	script = regexp.MustCompile("<(local-)?project-id>").ReplaceAllString(script, project.ID)
	file := filepath.Join(roaming, "example.ps1")
	putFixture(t, file, "\uFEFF"+script)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file)
	process.HideWindow(cmd) // The encoding belongs to the console, so it gets its own.
	cmd.Env = append(os.Environ(), "APPDATA="+roaming)
	output, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(filepath.Join(roaming, "result.txt"))
	want := "한글 프로젝트|completed|Verified the examples. Ready for review.|원본 \"1\""
	if err != nil || string(got) != want {
		t.Fatalf("got %q, %v\n%s", got, err, strings.TrimSpace(string(output)))
	}
}
