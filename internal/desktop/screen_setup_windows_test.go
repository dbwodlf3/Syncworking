//go:build !headless

package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

type sunshineBrowser struct {
	fileLauncher
	url string
}

func TestSSHHostSetupFirewall(t *testing.T) {
	// Exercise the setup block with in-process replacements for Windows service,
	// firewall and capability commands. No administrator prompt or system changes.
	const fixture = `
$ErrorActionPreference = 'Stop'
$tokens = $null
$parseErrors = $null
$ast = [Management.Automation.Language.Parser]::ParseFile((Resolve-Path 'openssh_setup.ps1').Path, [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count) { throw 'Invalid PowerShell setup script' }
$assignment = $ast.Find({ param($n) $n -is [Management.Automation.Language.AssignmentStatementAst] -and $n.Left.Extent.Text -eq '$configure' }, $true)
$setup = $assignment.Right.Expression.ScriptBlock.GetScriptBlock()
function Get-WindowsCapability { [pscustomobject]@{State=$state} }
function Add-WindowsCapability { $script:added=$true; [pscustomobject]@{RestartNeeded=$false} }
function Get-NetFirewallRule {
    if ($existing -or $added) { [pscustomobject]@{Name='OpenSSH-Server-In-TCP'} }
    [pscustomobject]@{Name='AnotherRule'}
}
function Set-NetFirewallRule {
    param([Parameter(ValueFromPipeline)]$rule, $RemoteAddress)
    process {
        if ($rule.Name -ne 'OpenSSH-Server-In-TCP' -or $RemoteAddress -ne 'LocalSubnet') { throw 'Unexpected rule' }
        $script:scoped=$true
    }
}
function Set-Service { param($Name, $StartupType); if ($Name -ne 'sshd' -or $StartupType -ne 'Automatic') { throw 'Unexpected service' } }
function Start-Service { param($Name); if ($Name -ne 'sshd') { throw 'Unexpected service' }; $script:started=$true }
foreach ($state in 'NotPresent', 'Installed') {
    foreach ($existing in $true, $false) {
        $script:scoped=$false
        $script:added=$false
        $script:started=$false
        & $setup
        if (!$started -or $added -ne ($state -eq 'NotPresent') -or $scoped -ne ($added -and !$existing)) {
            throw "Unexpected setup outcome for state=$state existing=$existing"
        }
    }
}`
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(t.Context(), shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", fixture)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("SSH setup policy: %v\n%s", err, out)
	}
}

func (browser *sunshineBrowser) OpenURL(url string) error {
	browser.url = url
	return nil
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
