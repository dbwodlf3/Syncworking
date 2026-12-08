# Run only when this PC's operator selects SSH hosting in Setup or Settings.
$ErrorActionPreference = 'Stop'
$env:PSModulePath = "$PSHOME\Modules"
$configure = {
    $ErrorActionPreference = 'Stop'
    $env:PSModulePath = [IO.Path]::Combine($PSHOME, 'Modules')
    $ruleName = 'OpenSSH-Server-In-TCP'
    $capability = Get-WindowsCapability -Online -Name 'OpenSSH.Server~~~~0.0.1.0'
    if ($capability.State -ne 'Installed') {
        $existingRule = Get-NetFirewallRule | Where-Object Name -eq $ruleName
        $installation = Add-WindowsCapability -Online -Name 'OpenSSH.Server~~~~0.0.1.0'
        # Narrow the rule created by the Windows feature. Keep operator-managed rules intact.
        if (-not $existingRule) {
            $newRule = Get-NetFirewallRule | Where-Object Name -eq $ruleName
            if ($newRule) {
                $newRule | Set-NetFirewallRule -RemoteAddress LocalSubnet
            }
        }
        if ($installation.RestartNeeded) { exit 3010 }
    }
    Set-Service -Name sshd -StartupType Automatic
    Start-Service -Name sshd
}
try {
    # Only the fixed script above is passed to the elevated Windows component.
    $parameters = '-NoLogo -NoProfile -NonInteractive -Command "& {' + $configure.ToString() + '}"'
    $child = Start-Process -FilePath (Join-Path $PSHOME 'powershell.exe') -WorkingDirectory $PSHOME -Verb RunAs -WindowStyle Hidden -ArgumentList $parameters -Wait -PassThru
    exit $child.ExitCode
} catch {
    if ($_.Exception.GetBaseException().NativeErrorCode -eq 1223) { exit 1223 }
    exit 1
}
