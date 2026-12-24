# Start the installed app with empty data folders. A second launch asks it to
# show its window, which works only after the page has loaded.
param([Parameter(Mandatory)][string] $App)
$ErrorActionPreference = 'Stop'

$data = Join-Path ([IO.Path]::GetTempPath()) "syncworking-$([guid]::NewGuid())"
$previous = $env:APPDATA, $env:LOCALAPPDATA
$env:APPDATA = (New-Item -ItemType Directory -Path "$data/roaming").FullName
$env:LOCALAPPDATA = (New-Item -ItemType Directory -Path "$data/local").FullName
$running = $second = $null
try {
    $running = [Diagnostics.Process]::Start($App)
    $deadline = (Get-Date).AddMinutes(1)
    while (!(Test-Path -LiteralPath "$env:APPDATA/Syncworking/agent-api-port")) {
        if ($running.HasExited) { throw "The installed app stopped with code $($running.ExitCode)." }
        if ((Get-Date) -gt $deadline) { throw 'The installed app did not start within a minute.' }
        Start-Sleep -Milliseconds 200
    }
    $webView = 'Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
    if (Test-Path "HKLM:\SOFTWARE\WOW6432Node\$webView", "HKCU:\Software\$webView" | Where-Object { $_ }) {
        # The first page on a new machine can take longer than a launch waits for it.
        $deadline = (Get-Date).AddMinutes(4)
        do {
            if ($second -and !$second.HasExited) { $second.Kill(); $second.WaitForExit() }
            $second = [Diagnostics.Process]::Start($App)
            $opened = $second.WaitForExit(45000) -and $second.ExitCode -eq 0
        } until ($opened -or $running.HasExited -or (Get-Date) -gt $deadline)
        if (!$opened) { throw 'The installed app did not open its window.' }
        Write-Host 'The installed app opened its window.'
    } else {
        Write-Warning 'Without the WebView2 runtime, only the start of the app was checked.'
    }
    if ($running.HasExited) { throw "The installed app stopped with code $($running.ExitCode)." }
} catch {
    Get-Content -LiteralPath "$env:APPDATA/Syncworking/desktop.log" -ErrorAction SilentlyContinue | Write-Host
    throw
} finally {
    foreach ($process in $second, $running) {
        if ($process -and !$process.HasExited) { $process.Kill(); $process.WaitForExit() }
    }
    $env:APPDATA, $env:LOCALAPPDATA = $previous
}
