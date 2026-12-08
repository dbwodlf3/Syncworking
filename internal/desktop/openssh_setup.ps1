# Hosting is selected locally in Setup or Settings. Opening a terminal can
# select the client-only block when the Windows SSH client is missing.
$ErrorActionPreference = 'Stop'
$env:PSModulePath = "$PSHOME\Modules"
$configure = {
    $ErrorActionPreference = 'Stop'
    $env:PSModulePath = [IO.Path]::Combine($PSHOME, 'Modules')
    $windowsRule = 'OpenSSH-Server-In-TCP'
    $managedRule = 'Syncworking-OpenSSH-In-TCP'
    $program = [IO.Path]::Combine([Environment]::SystemDirectory, 'OpenSSH', 'sshd.exe')

    function Test-PortRange($ranges, [int]$port) {
        foreach ($range in $ranges) {
            if ($range -eq [string]$port) { return $true }
            if ($range -match '^(\d+)-(\d+)$' -and $port -ge [int]$Matches[1] -and $port -le [int]$Matches[2]) { return $true }
        }
        return $false
    }

    $capability = Get-WindowsCapability -Online -Name 'OpenSSH.Server~~~~0.0.1.0'
    if ($capability.State -ne 'Installed') {
        $existingRule = Get-NetFirewallRule -PolicyStore PersistentStore | Where-Object Name -eq $windowsRule
        $installation = Add-WindowsCapability -Online -Name 'OpenSSH.Server~~~~0.0.1.0'
        if (-not $existingRule) {
            $newRule = Get-NetFirewallRule -PolicyStore PersistentStore | Where-Object Name -eq $windowsRule
            if ($newRule) {
                # The feature creates a port-22 allow rule before we know the
                # listener or the operator's policy. Evaluate those first.
                $newRule | Remove-NetFirewallRule
            }
        }
        if ($installation.RestartNeeded) { exit 3010 }
    }
    $service = Get-CimInstance -ClassName Win32_Service -Filter "Name='sshd'"
    $image = [Regex]::Escape($program)
    if (!$service -or $service.PathName -notmatch ('^(?:"' + $image + '"|' + $image + ')(?:\s|$)')) { exit 1001 }
    Set-Service -Name sshd -StartupType Automatic
    Start-Service -Name sshd

    # Only consider IPv4 sockets owned by the running Windows OpenSSH service.
    $service = Get-CimInstance -ClassName Win32_Service -Filter "Name='sshd'"
    if (!$service.ProcessId -or (Get-Process -Id $service.ProcessId).Path -ne $program) { exit 1001 }
    for ($attempt = 0; $attempt -lt 5; $attempt++) {
        $ports = @(Get-NetTCPConnection -State Listen | Where-Object {
            $_.OwningProcess -eq $service.ProcessId -and $_.LocalAddress -match '^\d+\.' -and $_.LocalAddress -notlike '127.*'
        } | Select-Object -ExpandProperty LocalPort | Sort-Object -Unique)
        if ($ports.Count) { break }
        Start-Sleep -Milliseconds 300
    }
    if (!$ports.Count) { exit 1001 }
    $port = [int]$ports[0]
    if ($ports -contains 22) { $port = 22 }

    # Preserve rules for this application, service or port, including narrower
    # address/profile restrictions and explicit administrator decisions.
    $named = @(Get-NetFirewallRule -PolicyStore ActiveStore -TracePolicyStore | Where-Object { $_.Name -in $windowsRule, $managedRule })
    $candidates = @(
        $named
        Get-NetFirewallPortFilter -PolicyStore ActiveStore | Where-Object {
            $_.Protocol -in 'TCP','6','Any','256' -and (Test-PortRange $_.LocalPort $port)
        } | Get-NetFirewallRule -PolicyStore ActiveStore
        Get-NetFirewallApplicationFilter -PolicyStore ActiveStore | Where-Object {
            $_.Program -and [Environment]::ExpandEnvironmentVariables($_.Program) -eq $program
        } | Get-NetFirewallRule -PolicyStore ActiveStore
        Get-NetFirewallServiceFilter -PolicyStore ActiveStore | Where-Object Service -eq 'sshd' | Get-NetFirewallRule -PolicyStore ActiveStore
    )
    $allowed = $false
    $restricted = $false
    foreach ($rule in ($candidates | Sort-Object Name -Unique)) {
        if ($rule.Name -in $windowsRule, $managedRule -and ($rule.Enabled -ne 'True' -or $rule.Action -ne 'Allow' -or $rule.Direction -ne 'Inbound')) { exit 1002 }
        if ($rule.Direction -ne 'Inbound') { continue }
        $app = [Environment]::ExpandEnvironmentVariables([string]($rule | Get-NetFirewallApplicationFilter).Program)
        $svc = ($rule | Get-NetFirewallServiceFilter).Service
        $filter = $rule | Get-NetFirewallPortFilter
        if ($app -notin 'Any',$program -or $svc -notin 'Any','sshd' -or $filter.Protocol -notin 'TCP','6','Any','256') { continue }
        if ($filter.LocalPort -notcontains 'Any' -and !(Test-PortRange $filter.LocalPort $port)) { continue }
        if ($rule.Enabled -eq 'True' -and $rule.Action -eq 'Block') { exit 1002 }
        if ($rule.Enabled -eq 'True' -and $rule.Action -eq 'Allow') { $allowed = $true } else { $restricted = $true }
    }
    if (!$allowed) {
        if ($restricted) { exit 1002 }
        $ours = $named | Where-Object Name -eq $managedRule
        if ($ours) {
            $filter = $ours | Get-NetFirewallPortFilter
            $app = [Environment]::ExpandEnvironmentVariables([string]($ours | Get-NetFirewallApplicationFilter).Program)
            if ($ours.PolicyStoreSourceType -ne 'Local' -or $app -ne $program -or $filter.Protocol -notin 'TCP','6') { exit 1002 }
            # Follow a changed sshd port while preserving every other restriction.
            Set-NetFirewallRule -PolicyStore PersistentStore -Name $managedRule -LocalPort $port
        } else {
            $null = New-NetFirewallRule -Name $managedRule -DisplayName 'Syncworking Windows OpenSSH (LAN)' -Direction Inbound -Action Allow -Protocol TCP -LocalPort $port -Program $program -RemoteAddress LocalSubnet -Profile Private,Domain
        }
        $effective = Get-NetFirewallRule -PolicyStore ActiveStore | Where-Object Name -eq $managedRule
        if (!$effective -or $effective.Enabled -ne 'True' -or $effective.Action -ne 'Allow' -or !(Test-PortRange ($effective | Get-NetFirewallPortFilter).LocalPort $port)) { exit 1002 }
    }
    return $port
}
if ($clientOnly) {
    $configure = {
        $ErrorActionPreference = 'Stop'
        $env:PSModulePath = [IO.Path]::Combine($PSHOME, 'Modules')
        $capability = Get-WindowsCapability -Online -Name 'OpenSSH.Client~~~~0.0.1.0'
        if ($capability.State -ne 'Installed') {
            $installation = Add-WindowsCapability -Online -Name 'OpenSSH.Client~~~~0.0.1.0'
            if ($installation.RestartNeeded) { exit 3010 }
        }
        return 0
    }
}
try {
    # RunAs has no stdout pipe. Return the port above the Windows error codes
    # without passing a writable file or project inputs across the UAC boundary.
    $command = 'exit (65536 + (& {' + $configure.ToString() + '}))'
    $parameters = '-NoLogo -NoProfile -NonInteractive -EncodedCommand ' + [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($command))
    $child = Start-Process -FilePath (Join-Path $PSHOME 'powershell.exe') -WorkingDirectory $PSHOME -Verb RunAs -WindowStyle Hidden -ArgumentList $parameters -Wait -PassThru
    if ($child.ExitCode -ge 65536 -and $child.ExitCode -le 131071) {
        [Console]::WriteLine($child.ExitCode - 65536)
        exit 0
    }
    exit $child.ExitCode
} catch {
    if ($_.Exception.GetBaseException().NativeErrorCode -eq 1223) { exit 1223 }
    exit 1
}
