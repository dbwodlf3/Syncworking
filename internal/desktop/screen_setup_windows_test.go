//go:build !headless

package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

type sunshineBrowser struct {
	fileLauncher
	url string
}

func TestSSHHostSetupFirewall(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	for _, tc := range []struct {
		scenario string
		exitCode int
	}{
		{"installed-missing", 0}, {"fresh", 0}, {"fresh-existing", 0}, {"fresh-custom", 0}, {"custom-port", 0},
		{"custom-scope", 0}, {"changed-port", 0}, {"loopback", 1001}, {"wrong-service", 1001},
		{"disabled", 1002}, {"blocked", 1002}, {"group-policy", 1002}, {"restart", 3010},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
				"& ([scriptblock]::Create((Get-Content -Raw testdata/ssh_setup_test.ps1)))")
			cmd.Env = append(os.Environ(), "SYNCWORKING_SSH_TEST="+tc.scenario)
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exitCode {
				t.Fatalf("setup exit: %v\\n%s", err, out)
			}
		})
	}
}

func (browser *sunshineBrowser) OpenURL(url string) error {
	browser.url = url
	return nil
}

func TestSSHSetupElevationBoundary(t *testing.T) {
	// Use the same command line as the desktop. The stand-in examines the
	// encoded script that RunAs would receive and returns a synthetic exit code.
	const standIn = `
function Start-Process {
    param($FilePath, $WorkingDirectory, $Verb, $WindowStyle, $ArgumentList, [switch]$PassThru, [switch]$Wait)
    if ($FilePath -ne (Join-Path $PSHOME 'powershell.exe') -or $WorkingDirectory -ne $PSHOME -or $Verb -ne 'RunAs' -or $WindowStyle -ne 'Hidden' -or !$Wait -or !$PassThru) { throw 'Unexpected elevation target' }
    if ($ArgumentList -notmatch '^-NoLogo -NoProfile -NonInteractive -EncodedCommand ([A-Za-z0-9+/=]+)$') { throw 'Unexpected arguments' }
    $childCode = [Text.Encoding]::Unicode.GetString([Convert]::FromBase64String($Matches[1]))
    $tokens = $null
    $parseErrors = $null
    $ast = [Management.Automation.Language.Parser]::ParseInput($childCode, [ref]$tokens, [ref]$parseErrors)
    if ($parseErrors.Count) { throw 'Damaged child script' }
    if ($clientOnly) {
        $names = $ast.FindAll({ param($n) $n -is [Management.Automation.Language.CommandAst] }, $true) | ForEach-Object { $_.GetCommandName() } | Where-Object { $_ }
        if ($names -notcontains 'Add-WindowsCapability' -or ($names | Where-Object { $_ -notin 'Add-WindowsCapability','Get-WindowsCapability' }) -or !$childCode.Contains('OpenSSH.Client~~~~0.0.1.0')) { throw 'Unexpected client privilege' }
        return [pscustomobject]@{ExitCode=65536}
    }
    if (!$childCode.Contains('OpenSSH.Server~~~~0.0.1.0') -or !$childCode.Contains('Get-NetTCPConnection') -or $childCode.Contains('OpenSSH.Client~~~~0.0.1.0')) { throw 'Unexpected host script' }
    [pscustomobject]@{ExitCode=67758}
}
`
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	for mode, want := range map[string]string{"$true": "0", "$false": "2222"} {
		cmd := exec.CommandContext(t.Context(), shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
			standIn+"$clientOnly = "+mode+"\n"+sshSetupScript)
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("elevation result for %s: %q, %v", mode, out, err)
		}
	}
}

func TestScreenToolSetup(t *testing.T) {
	original := os.Args
	t.Cleanup(func() { os.Args = original })
	for _, tc := range []struct {
		args, want []string
	}{
		{[]string{"--windows-login"}, nil},
		{[]string{"--install-Moonlight=", "--install-Sunshine="}, nil},
		{[]string{"--install-Sunshine=1"}, []string{"Sunshine"}},
		{[]string{"--setup-ssh-server=0"}, nil},
		{[]string{"--setup-ssh-server=1"}, []string{"OpenSSH"}},
		{[]string{"--install-Moonlight=1", "--setup-ssh-server=1"}, []string{"Moonlight", "OpenSSH"}},
		{[]string{"--install-Moonlight=1", "--install-Sunshine=1"}, []string{"Moonlight", "Sunshine"}},
	} {
		os.Args = append([]string{"Syncworking.exe"}, tc.args...)
		window := &WindowService{}
		if got := window.TakeRemoteInstallSelection(); !slices.Equal(got, tc.want) {
			t.Fatalf("installer selection for %v = %v", tc.args, got)
		}
		if got := window.TakeRemoteInstallSelection(); len(got) != 0 {
			t.Fatalf("replayed installer selection %v", got)
		}
	}

	programs := t.TempDir()
	t.Setenv("ProgramFiles", programs)
	t.Setenv("ProgramW6432", "")
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("LOCALAPPDATA", t.TempDir())
	browser := &sunshineBrowser{}
	window := &WindowService{Desktop: &Desktop{root: t.TempDir(), library: t.TempDir(), launcher: browser}}
	if err := window.InstallScreenTool("another-package"); err == nil {
		t.Fatal("accepted an arbitrary package")
	}
	if err := window.InstallScreenTool("Sunshine"); err == nil || browser.url != "" {
		t.Fatal("reported a successful installation without WinGet")
	}
	for _, tool := range screenTools {
		dir := filepath.Join(programs, tool.directory)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		putFixture(t, filepath.Join(dir, tool.executable), "stand-in")
		if err := window.InstallScreenTool(tool.name); err != nil {
			t.Fatal(err)
		}
		if tool.name == "Moonlight" && browser.url != "" {
			t.Fatal("viewer installation opened host settings")
		}
	}
	if browser.url != "https://localhost:47990/pin" {
		t.Fatalf("unexpected Sunshine URL %q", browser.url)
	}
}
